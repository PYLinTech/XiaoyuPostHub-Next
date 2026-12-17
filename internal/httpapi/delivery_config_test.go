package httpapi_test

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/settings"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

func generateTestClientPublicKey(t *testing.T) string {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatalf("marshal rsa public key: %v", err)
	}
	return base64.StdEncoding.EncodeToString(pubDER)
}

func TestDeliveryLocalDecryptMaxBytesConfig(t *testing.T) {
	env := newCloudDownloadTestEnvWithWorker(t, nil, false)
	clientPubB64 := generateTestClientPublicKey(t)

	type deliveryPlanResp struct {
		Purpose              store.Purpose      `json:"purpose"`
		Mode                 store.DeliveryMode `json:"mode"`
		ContentForm          string             `json:"contentForm"`
		URL                  string             `json:"url"`
		StreamURL            string             `json:"streamUrl"`
		LocalDecryptMaxBytes int64              `json:"localDecryptMaxBytes"`
		Encryption           *struct {
			KeyEnvelope string `json:"keyEnvelope"`
		} `json:"encryption"`
	}

	getSetupStatus := func() service.SetupStatus {
		t.Helper()
		code, res := doReq(t, http.MethodGet, env.srv.URL+"/api/setup/status", "", nil)
		if code != http.StatusOK || !res.OK {
			t.Fatalf("GET /api/setup/status failed: status=%d err=%+v", code, res.Error)
		}
		var st service.SetupStatus
		if err := json.Unmarshal(res.Data, &st); err != nil {
			t.Fatalf("unmarshal setup status: %v", err)
		}
		return st
	}

	getAdminSettings := func() map[string]string {
		t.Helper()
		code, res := doReq(t, http.MethodGet, env.srv.URL+"/api/admin/settings", env.adminToken, nil)
		if code != http.StatusOK || !res.OK {
			t.Fatalf("GET /api/admin/settings failed: status=%d err=%+v", code, res.Error)
		}
		var out map[string]string
		if err := json.Unmarshal(res.Data, &out); err != nil {
			t.Fatalf("unmarshal admin settings: %v", err)
		}
		return out
	}

	requestPlan := func(endpoint string, payload map[string]any) deliveryPlanResp {
		t.Helper()
		code, res := doReq(t, http.MethodPost, env.srv.URL+endpoint, env.adminToken, payload)
		if code != http.StatusOK || !res.OK {
			t.Fatalf("POST %s failed: status=%d err=%+v", endpoint, code, res.Error)
		}
		var plan deliveryPlanResp
		if err := json.Unmarshal(res.Data, &plan); err != nil {
			t.Fatalf("unmarshal delivery plan: %v", err)
		}
		return plan
	}

	isCiphertextMode := func(m store.DeliveryMode) bool {
		return m == store.DeliveryDirect || m == store.DeliveryProxy
	}

	// a) 默认配置为 314572800；小文件下载返回密文计划与默认上限
	st := getSetupStatus()
	if st.LocalDecryptMaxBytes != settings.DefaultLocalDecryptMaxBytes {
		t.Fatalf("default setup status localDecryptMaxBytes = %d, want %d", st.LocalDecryptMaxBytes, settings.DefaultLocalDecryptMaxBytes)
	}

	uploadFileDirect(t, env, env.adminToken, "/", "small.txt", []byte("hello local decrypt config"))
	smallPlan := requestPlan("/api/fs/download", map[string]any{
		"path":            "/small.txt",
		"clientPublicKey": clientPubB64,
	})
	if smallPlan.LocalDecryptMaxBytes != settings.DefaultLocalDecryptMaxBytes {
		t.Fatalf("small file plan localDecryptMaxBytes = %d, want %d", smallPlan.LocalDecryptMaxBytes, settings.DefaultLocalDecryptMaxBytes)
	}
	if !isCiphertextMode(smallPlan.Mode) || smallPlan.ContentForm != "ciphertext" || smallPlan.Encryption == nil || smallPlan.Encryption.KeyEnvelope == "" {
		t.Fatalf("expected ciphertext plan for small file, got %+v", smallPlan)
	}

	// b) 管理员调低为 1 MiB (1048576)，立即生效；2 MiB 文件下载强制降级为 proxy_decrypt，预览不强制降级
	code, res := doReq(t, http.MethodPut, env.srv.URL+"/api/admin/settings", env.adminToken, map[string]string{
		string(settings.KeyDeliveryLocalDecryptMaxBytes): "1048576",
	})
	if code != http.StatusOK || !res.OK {
		t.Fatalf("PUT /api/admin/settings(1048576) failed: status=%d err=%+v", code, res.Error)
	}

	st = getSetupStatus()
	if st.LocalDecryptMaxBytes != 1048576 {
		t.Fatalf("setup status localDecryptMaxBytes = %d, want 1048576", st.LocalDecryptMaxBytes)
	}

	twoMiB := bytes.Repeat([]byte("A"), 2<<20)
	uploadFileDirect(t, env, env.adminToken, "/", "two-mib.bin", twoMiB)

	for _, preferMode := range []string{"", "direct", "proxy"} {
		body := map[string]any{
			"path":            "/two-mib.bin",
			"clientPublicKey": clientPubB64,
		}
		if preferMode != "" {
			body["preferMode"] = preferMode
		}
		plan := requestPlan("/api/fs/download", body)
		if plan.Mode != store.DeliveryProxyDecrypt {
			t.Fatalf("preferMode=%q: expected proxy_decrypt downgrade for 2 MiB file, got %+v", preferMode, plan)
		}
		if plan.ContentForm != "plaintext" {
			t.Fatalf("preferMode=%q: expected contentForm=plaintext, got %+v", preferMode, plan)
		}
		if plan.Encryption != nil {
			t.Fatalf("preferMode=%q: expected no encryption on downgraded plan, got %+v", preferMode, plan.Encryption)
		}
		if plan.URL != "" {
			t.Fatalf("preferMode=%q: expected empty direct url on downgraded plan, got %q", preferMode, plan.URL)
		}
		if plan.LocalDecryptMaxBytes != 1048576 {
			t.Fatalf("preferMode=%q: expected localDecryptMaxBytes=1048576, got %d", preferMode, plan.LocalDecryptMaxBytes)
		}
	}

	previewPlan := requestPlan("/api/fs/preview", map[string]any{
		"path":            "/two-mib.bin",
		"clientPublicKey": clientPubB64,
	})
	if !isCiphertextMode(previewPlan.Mode) || previewPlan.ContentForm != "ciphertext" || previewPlan.Encryption == nil || previewPlan.Encryption.KeyEnvelope == "" {
		t.Fatalf("expected preview not to force proxy_decrypt downgrade, got %+v", previewPlan)
	}
	if previewPlan.LocalDecryptMaxBytes != 1048576 {
		t.Fatalf("preview plan localDecryptMaxBytes = %d, want 1048576", previewPlan.LocalDecryptMaxBytes)
	}

	// c) 管理员调高为 4 MiB (4194304)，同一个 2 MiB 文件恢复密文模式
	code, res = doReq(t, http.MethodPut, env.srv.URL+"/api/admin/settings", env.adminToken, map[string]string{
		string(settings.KeyDeliveryLocalDecryptMaxBytes): "4194304",
	})
	if code != http.StatusOK || !res.OK {
		t.Fatalf("PUT /api/admin/settings(4194304) failed: status=%d err=%+v", code, res.Error)
	}

	recoveredPlan := requestPlan("/api/fs/download", map[string]any{
		"path":            "/two-mib.bin",
		"clientPublicKey": clientPubB64,
	})
	if !isCiphertextMode(recoveredPlan.Mode) || recoveredPlan.ContentForm != "ciphertext" || recoveredPlan.Encryption == nil || recoveredPlan.Encryption.KeyEnvelope == "" {
		t.Fatalf("expected ciphertext plan after raising limit to 4 MiB, got %+v", recoveredPlan)
	}
	if recoveredPlan.LocalDecryptMaxBytes != 4194304 {
		t.Fatalf("recovered plan localDecryptMaxBytes = %d, want 4194304", recoveredPlan.LocalDecryptMaxBytes)
	}

	// d) 越界与非法值校验：全部返回 400 且配置保持不变
	for _, bad := range []string{"0", "-1", "100", "2147483649", "abc"} {
		code, _ = doReq(t, http.MethodPut, env.srv.URL+"/api/admin/settings", env.adminToken, map[string]string{
			string(settings.KeyDeliveryLocalDecryptMaxBytes): bad,
		})
		if code != http.StatusBadRequest {
			t.Fatalf("PUT invalid value %q: status = %d, want 400", bad, code)
		}
		cur := getAdminSettings()[string(settings.KeyDeliveryLocalDecryptMaxBytes)]
		if cur != "4194304" {
			t.Fatalf("after invalid PUT %q, setting changed to %q, want 4194304", bad, cur)
		}
	}

	// e) 权限：未登录和普通用户均被拒绝且配置不变
	code, _ = doReq(t, http.MethodPut, env.srv.URL+"/api/admin/settings", "", map[string]string{
		string(settings.KeyDeliveryLocalDecryptMaxBytes): "2097152",
	})
	if code != http.StatusUnauthorized && code != http.StatusForbidden {
		t.Fatalf("unauthenticated PUT /api/admin/settings: status = %d, want 401 or 403", code)
	}

	_, normalTok := createUserAndLogin(t, env, "normaluser", perm.GroupNormal)
	code, _ = doReq(t, http.MethodPut, env.srv.URL+"/api/admin/settings", normalTok, map[string]string{
		string(settings.KeyDeliveryLocalDecryptMaxBytes): "2097152",
	})
	if code != http.StatusUnauthorized && code != http.StatusForbidden {
		t.Fatalf("non-admin PUT /api/admin/settings: status = %d, want 401 or 403", code)
	}
	if cur := getAdminSettings()[string(settings.KeyDeliveryLocalDecryptMaxBytes)]; cur != "4194304" {
		t.Fatalf("after unauthorized PUTs, setting changed to %q, want 4194304", cur)
	}

	// f) 重置后恢复默认 314572800
	code, res = doReq(t, http.MethodPost, env.srv.URL+"/api/admin/settings/reset", env.adminToken, map[string]string{
		"key": string(settings.KeyDeliveryLocalDecryptMaxBytes),
	})
	if code != http.StatusOK || !res.OK {
		t.Fatalf("POST /api/admin/settings/reset failed: status=%d err=%+v", code, res.Error)
	}
	if cur := getAdminSettings()[string(settings.KeyDeliveryLocalDecryptMaxBytes)]; cur != "314572800" {
		t.Fatalf("after reset, admin setting = %q, want 314572800", cur)
	}
	st = getSetupStatus()
	if st.LocalDecryptMaxBytes != settings.DefaultLocalDecryptMaxBytes {
		t.Fatalf("after reset, setup status localDecryptMaxBytes = %d, want %d", st.LocalDecryptMaxBytes, settings.DefaultLocalDecryptMaxBytes)
	}
}
