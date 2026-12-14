// Package smtpd 是最小可用的入站 SMTP 协议服务器：EHLO/ESMTP SIZE、
// 可选 STARTTLS、每 IP 连接与速率限制，信封各阶段回调 mailin.Receiver。
// 它只负责"把字节变成信封 + 原始邮件"，不做任何存储与策略判断。
package smtpd

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/mailin"
)

const (
	defaultHostname           = "xiaoyuposthub"
	defaultMaxMessageBytes    = int64(25 << 20)
	defaultMaxConnsPerIP      = 10
	defaultMsgsPerMinute      = 60
	defaultInitialReadTimeout = 30 * time.Second
	defaultReadTimeout        = 5 * time.Minute
	// defaultConnTimeout 是单条连接的总时长上限。只读超时会逐次重置，
	// 对端只要持续慢速发字节就永远不触发——协程、socket 与 DATA 临时文件
	// 因此可以被无限期占住。总时长从 accept 起算，独立于每次读。
	defaultConnTimeout   = 10 * time.Minute
	defaultWriteTimeout  = 30 * time.Second
	maxOversizedDiscard  = int64(4 << 20)
	// defaultTempDir 留空时退回 os.TempDir。
	defaultTempDir = ""

	maxCommandLine = 4096
	maxDataLine    = 65536 // DATA 正文单行上限，超出即置 oversized 并丢弃到点行
	maxRecipients  = 100
	// maxInvalidRcptsPerConn 限制单条连接连续探测无效收件人地址的次数，防字典遍历。
	maxInvalidRcptsPerConn = 10
	// maxCommandsPerConn 限制单条连接可发出的命令总数。MAIL FROM 会触发一次
	// SPF 求值（最多 10 次 DNS 查询），而 RSET 可以无限次重置事务——没有这个
	// 上限，30 字节的客户端流量就能换来对任意域的 DNS 放大。
	maxCommandsPerConn = 500
)

// Event 描述入站 SMTP 协议层在连接/投递关键节点产生的观测事件。
type Event struct {
	Time       time.Time
	ConnID     string
	RemoteIP   string
	Helo       string
	TLS        bool
	TLSVersion string
	TLSCipher  string
	MailFrom   string
	Recipient  string
	Recipients []string
	SPF        string
	Stage      string // connect_reject | starttls | mail_reject | rcpt_reject | data_reject | data_receive_reject | data_ok
	Code       int
	Message    string
	Bytes      int64
	Duration   time.Duration
}

// Config 描述一台入站 SMTP 服务器的运行参数。
type Config struct {
	Receiver           mailin.Receiver
	Hostname           string        // EHLO 宣告名，默认 xiaoyuposthub
	MaxMessageBytes    int64         // <=0 用 25MiB
	MaxConnsPerIP      int           // <=0 用 10
	MessagesPerMinute  int           // <=0 用 60
	InitialReadTimeout time.Duration // <=0 用 30s（首个 EHLO/HELO 前的空闲超时）
	ReadTimeout        time.Duration // <=0 用 5min（每次读的空闲超时）
	ConnTimeout        time.Duration // <=0 用 10min（单连接总时长上限）
	TempDir            string        // DATA 临时目录，空串用 os.TempDir
	TLSConfig          *tls.Config   // 非 nil 才宣告 STARTTLS
	OnEvent            func(Event)   // 可选观测事件回调
}

func (c Config) withDefaults() Config {
	if c.Hostname == "" {
		c.Hostname = defaultHostname
	}
	if c.MaxMessageBytes <= 0 {
		c.MaxMessageBytes = defaultMaxMessageBytes
	}
	if c.MaxConnsPerIP <= 0 {
		c.MaxConnsPerIP = defaultMaxConnsPerIP
	}
	if c.MessagesPerMinute <= 0 {
		c.MessagesPerMinute = defaultMsgsPerMinute
	}
	if c.InitialReadTimeout <= 0 {
		c.InitialReadTimeout = defaultInitialReadTimeout
	}
	if c.ReadTimeout <= 0 {
		c.ReadTimeout = defaultReadTimeout
	}
	if c.ConnTimeout <= 0 {
		c.ConnTimeout = defaultConnTimeout
	}
	if c.TempDir == "" {
		c.TempDir = defaultTempDir
	}
	return c
}

// Server 接受 SMTP 入站连接。零值不可用，必须经 New 构造。
type Server struct {
	cfg     Config
	lim     *limiter
	connSeq uint64

	wg      sync.WaitGroup
	mu      sync.Mutex
	ln      net.Listener
	closed  bool
	closeCh chan struct{}
}

// New 构造服务器（尚未监听）。
func New(cfg Config) *Server {
	cfg = cfg.withDefaults()
	return &Server{
		cfg:     cfg,
		lim:     newLimiter(cfg.MaxConnsPerIP, cfg.MessagesPerMinute, time.Now),
		closeCh: make(chan struct{}),
	}
}

// Serve 在给定 listener 上接受连接直到 Shutdown 或 listener 失效。
func (s *Server) Serve(ln net.Listener) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = ln.Close()
		return nil
	}
	s.ln = ln
	s.mu.Unlock()
	for {
		conn, err := ln.Accept()
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed {
				s.wg.Wait()
				return nil
			}
			return err
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			_ = conn.Close()
			s.wg.Wait()
			return nil
		}
		s.wg.Add(1)
		s.mu.Unlock()
		go s.handle(conn)
	}
}

// Shutdown 关闭 listener 并等待在途连接处理结束（或 ctx 超时）。
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	ln := s.ln
	s.mu.Unlock()
	close(s.closeCh)
	if ln != nil {
		_ = ln.Close()
	}
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// connState 是一条 SMTP 连接的会话状态。
type connState struct {
	connID       string
	remoteIP     string
	helo         string
	tls          bool
	tlsVersion   string
	tlsCipher    string
	mailSet      bool
	mailFrom     string
	declaredSize int64
	rcpts        []string
	seen         map[string]struct{}
	spfResult    string
	// commands 是本连接已处理过的命令数，用于封顶 SPF/DNS 放大。
	commands     int
	invalidRcpts int
}

func (s *Server) emit(ev Event) {
	if s.cfg.OnEvent == nil {
		return
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	s.cfg.OnEvent(ev)
}

// readLine 读一行（含结尾换行）并做两件事：
//
//  1. 在**分配之前**封顶。bufio.Reader.ReadBytes 会为一条没有换行符的长行
//     持续追加分片并最终按总长再分配一次，因此"先读完再判断长度"等于
//     没有限制——对端不发换行就能让内存按已发送字节数增长。
//  2. 超限时丢弃该行余下字节直到换行，保持状态机与协议同步（否则残留字节
//     会被当成下一条命令解析）。
//
// 超长时返回 truncated=true，调用方据此回 500/置 oversized。
func readLine(r *bufio.Reader, max int) (line []byte, truncated bool, endsCRLF bool, err error) {
	buf := make([]byte, 0, 256)
	var prev2, prev1 byte
	for {
		frag, rerr := r.ReadSlice('\n')
		if len(frag) >= 2 {
			prev2, prev1 = frag[len(frag)-2], frag[len(frag)-1]
		} else if len(frag) == 1 {
			prev2, prev1 = prev1, frag[0]
		}
		if len(frag) > 0 && !truncated {
			if room := max - len(buf); room > 0 {
				if len(frag) > room {
					buf = append(buf, frag[:room]...)
					truncated = true
				} else {
					buf = append(buf, frag...)
				}
			} else {
				truncated = true
			}
		}
		if rerr == nil {
			return buf, truncated, prev2 == '\r' && prev1 == '\n', nil
		}
		if errors.Is(rerr, bufio.ErrBufferFull) {
			continue // 分片已丢弃或已记账，继续读到换行
		}
		return buf, truncated, false, rerr
	}
}

func (st *connState) resetTransaction() {
	st.mailSet = false
	st.mailFrom = ""
	st.declaredSize = 0
	st.rcpts = nil
	st.seen = map[string]struct{}{}
	st.spfResult = ""
}

func (st *connState) resetSession() {
	st.helo = ""
	st.tls = false
	st.tlsVersion = ""
	st.tlsCipher = ""
	st.resetTransaction()
}

func (s *Server) writef(conn net.Conn, connDeadline time.Time, format string, args ...any) {
	dl := time.Now().Add(defaultWriteTimeout)
	if !connDeadline.IsZero() && dl.After(connDeadline) {
		dl = connDeadline
	}
	_ = conn.SetWriteDeadline(dl)
	_, _ = fmt.Fprintf(conn, format, args...)
}

func (st *connState) newEvent(stage string, code int, msg string) Event {
	return Event{
		ConnID:     st.connID,
		RemoteIP:   st.remoteIP,
		Helo:       st.helo,
		TLS:        st.tls,
		TLSVersion: st.tlsVersion,
		TLSCipher:  st.tlsCipher,
		MailFrom:   st.mailFrom,
		SPF:        st.spfResult,
		Stage:      stage,
		Code:       code,
		Message:    msg,
	}
}

func (s *Server) handle(rawConn net.Conn) {
	defer s.wg.Done()
	connID := fmt.Sprintf("smtp-%06x", atomic.AddUint64(&s.connSeq, 1))
	remoteIP := ""
	if rawConn.RemoteAddr() != nil {
		if host, _, err := net.SplitHostPort(rawConn.RemoteAddr().String()); err == nil {
			remoteIP = host
		}
	}

	if !s.lim.acquire(remoteIP) {
		s.writef(rawConn, time.Time{}, "421 %s too many connections from your address\r\n", s.cfg.Hostname)
		s.emit(Event{
			ConnID: connID, RemoteIP: remoteIP, Stage: "connect_reject",
			Code: 421, Message: "too many connections from your address",
		})
		_ = rawConn.Close()
		return
	}

	conn := rawConn
	defer func() {
		s.lim.release(remoteIP)
		_ = conn.Close()
		if conn != rawConn {
			_ = rawConn.Close()
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 连接总时长上限。readDeadline 只在"每次读"上重置，慢速持续发送的
	// 对端永远不触发；总时长从 accept 起算，独立于每一次读。
	connDeadline := time.Now().Add(s.cfg.ConnTimeout)
	s.writef(conn, connDeadline, "220 %s ESMTP XiaoyuPostHub-Next\r\n", s.cfg.Hostname)

	reader := bufio.NewReader(conn)
	st := &connState{connID: connID, remoteIP: remoteIP, seen: map[string]struct{}{}}

	// 关闭时中断在途连接：只关 listener 的话，已建立的连接会一直跑到
	// 自己的超时，设置热生效因此无法真正踢掉它们。
	watchDone := make(chan struct{})
	defer close(watchDone)
	go func(c net.Conn) {
		select {
		case <-s.closeCh:
			cancel()
			_ = c.Close()
		case <-watchDone:
		}
	}(rawConn)

	for {
		if time.Now().After(connDeadline) {
			return
		}
		readTO := s.cfg.ReadTimeout
		if st.helo == "" && s.cfg.InitialReadTimeout > 0 && s.cfg.InitialReadTimeout < readTO {
			readTO = s.cfg.InitialReadTimeout
		}
		deadline := time.Now().Add(readTO)
		if deadline.After(connDeadline) {
			deadline = connDeadline
		}
		_ = conn.SetReadDeadline(deadline)
		line, truncated, _, err := readLine(reader, maxCommandLine)
		if err != nil {
			return // IO 错误 / 超时 / 对端关闭：静默结束
		}
		if truncated {
			s.writef(conn, connDeadline, "500 command line too long\r\n")
			continue
		}
		// 命令总数封顶：MAIL FROM 每次都会触发 SPF 求值（最多 10 次 DNS 查询），
		// 而 RSET 可无限次重置事务。没有这个上限，几十字节的客户端流量就能
		// 换来对任意域的持续 DNS 放大。
		st.commands++
		if st.commands > maxCommandsPerConn {
			s.writef(conn, connDeadline, "421 4.5.2 Too many commands\r\n")
			s.emit(st.newEvent("connect_reject", 421, "too many commands"))
			return
		}
		keepGoing, upConn, upReader := s.serveCommand(ctx, conn, reader, line, st, connDeadline)
		if upConn != nil {
			conn = upConn
		}
		if upReader != nil {
			reader = upReader
		}
		if !keepGoing {
			return
		}
	}
}

// serveCommand 处理一条命令。返回 keepGoing=false 表示应关闭连接；
// STARTTLS 成功时返回升级后的 conn/reader。
func (s *Server) serveCommand(ctx context.Context, conn net.Conn, reader *bufio.Reader,
	raw []byte, st *connState, connDeadline time.Time) (bool, net.Conn, *bufio.Reader) {
	line := strings.TrimRight(string(raw), "\r\n")
	if line == "" {
		s.writef(conn, connDeadline, "500 empty command\r\n")
		return true, nil, nil
	}
	verb, arg, _ := strings.Cut(line, " ")
	verb = strings.ToUpper(verb)
	arg = strings.TrimSpace(arg)

	switch verb {
	case "EHLO", "HELO":
		s.cmdGreet(conn, connDeadline, verb, arg, st)
	case "STARTTLS":
		if up, upr, ok := s.cmdStartTLS(conn, reader, arg, st, connDeadline); ok {
			if up == nil {
				return false, nil, nil // 握手失败或违规流水线：关连接
			}
			return true, up, upr
		}
	case "MAIL":
		s.cmdMail(ctx, conn, connDeadline, arg, st)
	case "RCPT":
		if !s.cmdRcpt(ctx, conn, connDeadline, arg, st) {
			return false, nil, nil
		}
	case "DATA":
		if !s.cmdData(ctx, conn, connDeadline, reader, st) {
			return false, nil, nil
		}
	case "RSET":
		st.resetTransaction()
		s.writef(conn, connDeadline, "250 2.0.0 Ok\r\n")
	case "NOOP":
		s.writef(conn, connDeadline, "250 2.0.0 Ok\r\n")
	case "VRFY":
		s.writef(conn, connDeadline, "252 Cannot VRFY\r\n")
	case "QUIT":
		s.writef(conn, connDeadline, "221 2.0.0 Bye\r\n")
		return false, nil, nil
	default:
		s.writef(conn, connDeadline, "502 5.5.1 Command not implemented\r\n")
	}
	return true, nil, nil
}

func (s *Server) cmdGreet(conn net.Conn, connDeadline time.Time, verb, arg string, st *connState) {
	if arg == "" || strings.ContainsAny(arg, " \t\r\n") {
		s.writef(conn, connDeadline, "501 5.5.2 Invalid domain/address argument\r\n")
		return
	}
	safeArg := sanitizeText(arg)
	// 重新 EHLO/HELO 开始一个新事务（RFC 5321）。
	st.resetTransaction()
	st.helo = safeArg

	if verb == "EHLO" {
		s.writef(conn, connDeadline, "250-%s Hello %s\r\n", s.cfg.Hostname, safeArg)
		s.writef(conn, connDeadline, "250-SIZE %d\r\n", s.cfg.MaxMessageBytes)
		s.writef(conn, connDeadline, "250-8BITMIME\r\n")
		s.writef(conn, connDeadline, "250-SMTPUTF8\r\n")
		if s.cfg.TLSConfig != nil && !st.tls {
			s.writef(conn, connDeadline, "250-STARTTLS\r\n")
		}
		s.writef(conn, connDeadline, "250 HELP\r\n")
	} else {
		s.writef(conn, connDeadline, "250 %s Hello %s\r\n", s.cfg.Hostname, safeArg)
	}
}

// cmdStartTLS 返回 (tlsConn, reader, 是否进入了 TLS 流程)。
// ok=true 且 tlsConn=nil 表示握手失败或存在流水线注入应关连接。
func (s *Server) cmdStartTLS(conn net.Conn, reader *bufio.Reader, arg string, st *connState, connDeadline time.Time) (net.Conn, *bufio.Reader, bool) {
	if s.cfg.TLSConfig == nil {
		s.writef(conn, connDeadline, "502 5.5.1 STARTTLS not offered\r\n")
		return nil, nil, false
	}
	if arg != "" {
		s.writef(conn, connDeadline, "501 5.5.4 Syntax error (no parameters allowed)\r\n")
		return nil, nil, false
	}
	if st.helo == "" {
		s.writef(conn, connDeadline, "503 5.5.1 Send EHLO first\r\n")
		return nil, nil, false
	}
	if st.tls {
		s.writef(conn, connDeadline, "503 5.5.1 TLS already active\r\n")
		return nil, nil, false
	}
	if reader.Buffered() > 0 {
		s.writef(conn, connDeadline, "501 5.5.4 Pipelining after STARTTLS not allowed\r\n")
		s.emit(Event{
			ConnID: st.connID, RemoteIP: st.remoteIP, Helo: st.helo,
			Stage: "starttls", Code: 501, Message: "pipelining after STARTTLS not allowed",
		})
		return nil, nil, true
	}
	s.writef(conn, connDeadline, "220 2.0.0 Ready to start TLS\r\n")
	tlsConn := tls.Server(conn, s.cfg.TLSConfig.Clone())
	dl := time.Now().Add(30 * time.Second)
	if dl.After(connDeadline) {
		dl = connDeadline
	}
	_ = conn.SetDeadline(dl)
	if err := tlsConn.Handshake(); err != nil {
		s.emit(Event{
			ConnID: st.connID, RemoteIP: st.remoteIP, Helo: st.helo,
			Stage: "starttls", Code: 454, Message: sanitizeText(err.Error()),
		})
		return nil, nil, true
	}
	_ = tlsConn.SetDeadline(time.Time{})
	cs := tlsConn.ConnectionState()
	// 升级后信封清空，客户端必须重新 EHLO。
	st.resetSession()
	st.tls = true
	st.tlsVersion = tls.VersionName(cs.Version)
	st.tlsCipher = tls.CipherSuiteName(cs.CipherSuite)
	s.emit(Event{
		ConnID: st.connID, RemoteIP: st.remoteIP, Helo: st.helo,
		TLS: true, TLSVersion: st.tlsVersion, TLSCipher: st.tlsCipher,
		Stage: "starttls", Code: 220, Message: "TLS established",
	})
	return net.Conn(tlsConn), bufio.NewReader(tlsConn), true
}

// parsePath 解析 `FROM:<addr> PARAM=...` / `TO:<addr>`，返回地址与剩余参数。
func parsePath(arg, keyword string) (addr string, params map[string]string, ok bool) {
	up := strings.ToUpper(arg)
	if !strings.HasPrefix(up, keyword+":") {
		return "", nil, false
	}
	rest := strings.TrimSpace(arg[len(keyword)+1:])
	start := strings.IndexByte(rest, '<')
	end := strings.IndexByte(rest, '>')
	if start < 0 || end < start {
		return "", nil, false
	}
	addr = strings.TrimSpace(rest[:start])
	if addr != "" {
		return "", nil, false
	}
	addr = rest[start+1 : end]
	params = map[string]string{}
	for _, p := range strings.Fields(rest[end+1:]) {
		k, v, has := strings.Cut(p, "=")
		if has {
			params[strings.ToUpper(k)] = v
		}
	}
	return addr, params, true
}

func (s *Server) cmdMail(ctx context.Context, conn net.Conn, connDeadline time.Time, arg string, st *connState) {
	if st.helo == "" {
		s.writef(conn, connDeadline, "503 5.5.1 Send EHLO first\r\n")
		return
	}
	if st.mailSet {
		s.writef(conn, connDeadline, "503 5.5.1 Nested MAIL command\r\n")
		return
	}
	from, params, ok := parsePath(arg, "FROM")
	if !ok || !utf8.ValidString(from) {
		s.writef(conn, connDeadline, "501 5.5.4 Syntax: MAIL FROM:<address>\r\n")
		return
	}
	var size int64
	if v := params["SIZE"]; v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			s.writef(conn, connDeadline, "501 5.5.4 Invalid SIZE parameter\r\n")
			return
		}
		size = n
		if size > s.cfg.MaxMessageBytes {
			s.writef(conn, connDeadline, "552 5.3.4 Message exceeds fixed size limit %d\r\n", s.cfg.MaxMessageBytes)
			ev := st.newEvent("mail_reject", 552, fmt.Sprintf("declared SIZE %d exceeds limit %d", size, s.cfg.MaxMessageBytes))
			ev.MailFrom = from
			s.emit(ev)
			return
		}
	}
	result, err := s.cfg.Receiver.CheckSender(ctx, st.remoteIP, st.helo, from)
	if err != nil {
		code, msg := s.replyReceiverError(conn, connDeadline, err)
		ev := st.newEvent("mail_reject", code, msg)
		ev.MailFrom = from
		ev.SPF = result
		s.emit(ev)
		return
	}
	st.mailSet = true
	st.mailFrom = from
	st.declaredSize = size
	st.spfResult = result
	s.writef(conn, connDeadline, "250 2.1.0 Sender ok\r\n")
}

func (s *Server) cmdRcpt(ctx context.Context, conn net.Conn, connDeadline time.Time, arg string, st *connState) bool {
	if !st.mailSet {
		s.writef(conn, connDeadline, "503 5.5.1 Send MAIL first\r\n")
		return true
	}
	if len(st.rcpts) >= maxRecipients {
		s.writef(conn, connDeadline, "452 4.5.3 Too many recipients\r\n")
		return true
	}
	addr, _, ok := parsePath(arg, "TO")
	if !ok || !utf8.ValidString(addr) {
		s.writef(conn, connDeadline, "501 5.5.4 Syntax: RCPT TO:<address>\r\n")
		return true
	}
	key := strings.ToLower(strings.TrimSpace(addr))
	if _, dup := st.seen[key]; dup {
		// 重复收件人幂等回应，不重复记账。
		s.writef(conn, connDeadline, "250 2.1.5 Recipient ok (duplicate)\r\n")
		return true
	}
	if err := s.cfg.Receiver.VerifyRecipient(ctx, addr, st.declaredSize); err != nil {
		st.invalidRcpts++
		if st.invalidRcpts >= maxInvalidRcptsPerConn {
			s.writef(conn, connDeadline, "421 4.7.0 Too many invalid recipients\r\n")
			ev := st.newEvent("connect_reject", 421, "too many invalid recipients")
			ev.Recipient = addr
			s.emit(ev)
			return false
		}
		code, msg := s.replyReceiverError(conn, connDeadline, err)
		ev := st.newEvent("rcpt_reject", code, msg)
		ev.Recipient = addr
		s.emit(ev)
		return true
	}
	st.seen[key] = struct{}{}
	st.rcpts = append(st.rcpts, addr)
	s.writef(conn, connDeadline, "250 2.1.5 Recipient ok\r\n")
	return true
}

func (s *Server) cmdData(ctx context.Context, conn net.Conn, connDeadline time.Time, reader *bufio.Reader, st *connState) bool {
	if !st.mailSet {
		s.writef(conn, connDeadline, "503 5.5.1 Send MAIL first\r\n")
		return true
	}
	if len(st.rcpts) == 0 {
		s.writef(conn, connDeadline, "503 5.5.1 No valid recipients\r\n")
		return true
	}
	emitDataEvent := func(stage string, code int, msg string, nbytes int64, dur time.Duration) {
		ev := st.newEvent(stage, code, msg)
		ev.Recipients = append([]string(nil), st.rcpts...)
		ev.Bytes = nbytes
		ev.Duration = dur
		s.emit(ev)
	}
	if !s.lim.allowMessage(st.remoteIP) {
		s.writef(conn, connDeadline, "451 4.7.1 Rate limit exceeded, try again later\r\n")
		emitDataEvent("data_reject", 451, "rate limit exceeded", 0, 0)
		return true
	}
	dataStart := time.Now()

	if s.cfg.TempDir != "" {
		if err := os.MkdirAll(s.cfg.TempDir, 0o700); err != nil {
			s.writef(conn, connDeadline, "451 4.3.0 Local spool unavailable\r\n")
			emitDataEvent("data_reject", 451, "local spool unavailable", 0, time.Since(dataStart))
			st.resetTransaction()
			return true
		}
	}
	f, err := os.CreateTemp(s.cfg.TempDir, "smtpd-*")
	if err != nil {
		s.writef(conn, connDeadline, "451 4.3.0 Local spool unavailable\r\n")
		emitDataEvent("data_reject", 451, "local spool unavailable", 0, time.Since(dataStart))
		st.resetTransaction()
		return true
	}
	tempName := f.Name()
	defer os.Remove(tempName)

	s.writef(conn, connDeadline, "354 Start mail input; end with <CRLF>.<CRLF>\r\n")

	var written int64
	var discarded int64
	oversized := false
	spoolErr := false
	prevCRLF := true
	for {
		if time.Now().After(connDeadline) {
			f.Close()
			return false
		}
		dl := time.Now().Add(s.cfg.ReadTimeout)
		if dl.After(connDeadline) {
			dl = connDeadline
		}
		_ = conn.SetReadDeadline(dl)
		// DATA 正文同样要在缓冲前封顶：这里原本完全没有行长上限，一条超长
		// 行会让 bufio 按已收到的字节数持续分配。超限即置 oversized 并把
		// 该行丢弃到换行，保持与点行协议的同步。
		raw, truncated, endsWithCRLF, rerr := readLine(reader, maxDataLine)
		if rerr != nil {
			// 对端在点行之前断开：丢弃半成品，连接随之关闭。
			f.Close()
			return false
		}
		if prevCRLF && !truncated && string(raw) == ".\r\n" {
			break
		}
		if truncated {
			oversized = true
		}
		if oversized || spoolErr {
			discarded += int64(len(raw))
			prevCRLF = endsWithCRLF
			if discarded > maxOversizedDiscard {
				f.Close()
				if spoolErr {
					s.writef(conn, connDeadline, "451 4.3.0 Local spool error\r\n")
					emitDataEvent("data_reject", 451, "local spool error", written+discarded, time.Since(dataStart))
				} else {
					s.writef(conn, connDeadline, "552 5.3.4 Message exceeds size limit %d\r\n", s.cfg.MaxMessageBytes)
					emitDataEvent("data_reject", 552, "message exceeds size limit", written+discarded, time.Since(dataStart))
				}
				return false
			}
			continue
		}

		body := raw
		crlf := ""
		switch {
		case len(body) >= 2 && body[len(body)-2] == '\r' && body[len(body)-1] == '\n':
			body = body[:len(body)-2]
			crlf = "\r\n"
		case len(body) >= 1 && body[len(body)-1] == '\n':
			body = body[:len(body)-1]
			crlf = "\n"
		}
		if prevCRLF && len(body) > 0 && body[0] == '.' {
			body = body[1:] // 点消除
		}
		n, werr := f.Write(body)
		written += int64(n)
		if werr == nil && crlf != "" {
			nn, cwerr := f.WriteString(crlf)
			written += int64(nn)
			werr = cwerr
		}
		if werr != nil {
			spoolErr = true
		} else if written > s.cfg.MaxMessageBytes {
			oversized = true
		}
		prevCRLF = endsWithCRLF
	}
	if spoolErr {
		f.Close()
		s.writef(conn, connDeadline, "451 4.3.0 Local spool error\r\n")
		emitDataEvent("data_reject", 451, "local spool error", written, time.Since(dataStart))
		st.resetTransaction()
		return true
	}
	if oversized {
		f.Close()
		s.writef(conn, connDeadline, "552 5.3.4 Message exceeds size limit %d\r\n", s.cfg.MaxMessageBytes)
		emitDataEvent("data_reject", 552, "message exceeds size limit", written, time.Since(dataStart))
		st.resetTransaction()
		return true
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		s.writef(conn, connDeadline, "451 4.3.0 Local spool error\r\n")
		emitDataEvent("data_reject", 451, "local spool error", written, time.Since(dataStart))
		st.resetTransaction()
		return true
	}
	rcptsCopy := append([]string(nil), st.rcpts...)
	rerr := s.cfg.Receiver.Receive(ctx, mailin.Envelope{
		ConnID:     st.connID,
		RemoteIP:   st.remoteIP,
		Helo:       st.helo,
		TLSUsed:    st.tls,
		TLSVersion: st.tlsVersion,
		TLSCipher:  st.tlsCipher,
		MailFrom:   st.mailFrom,
		Recipients: rcptsCopy,
		SPFResult:  st.spfResult,
	}, f)
	f.Close()
	if rerr != nil {
		code, msg := s.replyReceiverError(conn, connDeadline, rerr)
		emitDataEvent("data_receive_reject", code, msg, written, time.Since(dataStart))
	} else {
		s.writef(conn, connDeadline, "250 2.0.0 Ok queued\r\n")
		emitDataEvent("data_ok", 250, "Ok queued", written, time.Since(dataStart))
	}
	st.resetTransaction()
	return true
}

// replyReceiverError 把 Receiver 的错误映射成 SMTP 应答：
// *StatusError 用其自带码，其它一律 451（让对方安全重试）。
func (s *Server) replyReceiverError(conn net.Conn, connDeadline time.Time, err error) (int, string) {
	if se := mailin.AsStatusError(err); se != nil {
		msg := sanitizeText(se.Message)
		s.writef(conn, connDeadline, "%d %s\r\n", se.Code, msg)
		return se.Code, msg
	}
	msg := "4.3.0 Local processing error"
	s.writef(conn, connDeadline, "451 %s\r\n", msg)
	return 451, msg
}

// sanitizeText 防止业务错误文本里混入 CR/LF 做应答注入。
func sanitizeText(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 256 {
		s = s[:256]
	}
	return s
}
