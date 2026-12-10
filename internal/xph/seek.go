package xph

import (
	"bytes"
	"context"
	"crypto/cipher"
	"io"
	"sync"
)

// OpenRange 按 (offset, length) 打开底层密文流；length <= 0 表示读到末尾。
type OpenRange func(ctx context.Context, offset, length int64) (io.ReadCloser, error)

// DecryptSeek 返回一个从明文 offset 起读 limit 字节的解密流（limit <= 0 表示读到末尾）。
//
// 只打开一次底层密文流：先按块对齐算出所需密文区间，再按需逐块读出、复用缓冲区原位解密、
// 丢弃块首偏移与尾部越界部分。内存占用与单块大小相当，与文件体积无关。
func DecryptSeek(ctx context.Context, open OpenRange, hdr Header, dek []byte, offset, limit int64) (io.ReadCloser, error) {
	if err := hdr.Validate(); err != nil {
		return nil, err
	}
	aead, err := newAEAD(dek)
	if err != nil {
		return nil, err
	}
	if offset < 0 || offset > hdr.PlainSize {
		return nil, ErrBadRange
	}
	remaining := hdr.PlainSize - offset
	if limit <= 0 || limit > remaining {
		limit = remaining
	}
	if limit <= 0 {
		return io.NopCloser(bytes.NewReader(nil)), nil
	}

	first, last, start, end, skip, err := hdr.ChunkRange(offset, limit)
	if err != nil {
		return nil, err
	}

	readCtx, cancel := context.WithCancel(ctx)
	rc, err := open(readCtx, start, end-start)
	if err != nil {
		cancel()
		return nil, err
	}

	return &seekReader{
		ctx:       readCtx,
		cancel:    cancel,
		rc:        rc,
		hdr:       hdr,
		aead:      aead,
		aad:       hdr.AAD(),
		index:     first,
		last:      last,
		remaining: limit,
		skip:      skip,
	}, nil
}

// seekReader 按需拉取解密分块，并在 Close 时幂等地关闭底层流与取消上下文。
type seekReader struct {
	ctx       context.Context
	cancel    context.CancelFunc
	rc        io.ReadCloser
	closeOnce sync.Once

	hdr       Header
	aead      cipher.AEAD
	aad       []byte
	index     int64
	last      int64
	remaining int64
	skip      int64

	buf       []byte
	nonce     [NonceSize]byte
	pending   []byte
	pendingAt int
	err       error
}

func (r *seekReader) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	for {
		if r.pendingAt < len(r.pending) {
			n := copy(p, r.pending[r.pendingAt:])
			r.pendingAt += n
			return n, nil
		}
		if r.remaining <= 0 || r.index > r.last {
			r.err = io.EOF
			_ = r.Close()
			return 0, io.EOF
		}
		if err := r.ctx.Err(); err != nil {
			r.err = err
			_ = r.Close()
			return 0, err
		}
		if err := r.nextBlock(); err != nil {
			r.err = err
			_ = r.Close()
			return 0, err
		}
	}
}

func (r *seekReader) nextBlock() error {
	cipherLen := r.hdr.BlockCipherLen(r.index)
	if cipherLen <= 0 {
		return ErrBadCipherSize
	}
	if int64(cap(r.buf)) < cipherLen {
		r.buf = make([]byte, cipherLen)
	}
	buf := r.buf[:cipherLen]
	if _, err := io.ReadFull(r.rc, buf); err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return ErrShortCipher
		}
		return err
	}
	fillBlockNonce(r.nonce[:], r.hdr.NoncePrefix, r.index)
	plain, err := r.aead.Open(buf[:0], r.nonce[:], buf, r.aad)
	if err != nil {
		return err
	}
	from := r.skip
	if from > int64(len(plain)) {
		from = int64(len(plain))
	}
	chunk := plain[from:]
	if int64(len(chunk)) > r.remaining {
		chunk = chunk[:r.remaining]
	}
	r.remaining -= int64(len(chunk))
	r.skip = 0
	r.index++
	r.pending = chunk
	r.pendingAt = 0
	return nil
}

func (r *seekReader) Close() error {
	var closeErr error
	r.closeOnce.Do(func() {
		r.cancel()
		if r.rc != nil {
			closeErr = r.rc.Close()
		}
	})
	return closeErr
}
