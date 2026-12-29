package service

import (
	"testing"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

func TestSelectDeliveryMode(t *testing.T) {
	const limit = 100
	for _, tc := range []struct {
		name   string
		change func(*DeliveryRequest, *storage.BackendConfig)
		want   store.DeliveryMode
	}{
		{"at download limit", nil, store.DeliveryDirect},
		{"download above limit", func(r *DeliveryRequest, _ *storage.BackendConfig) {
			r.File.SizePlain++
			r.PreferMode = store.DeliveryDirect
		}, store.DeliveryProxyDecrypt},
		{"preview above download limit", func(r *DeliveryRequest, _ *storage.BackendConfig) {
			r.File.SizePlain++
			r.Purpose = store.PurposePreview
		}, store.DeliveryDirect},
		{"explicit proxy overrides direct default", func(r *DeliveryRequest, _ *storage.BackendConfig) {
			r.PreferMode = store.DeliveryProxy
		}, store.DeliveryProxy},
		{"explicit direct overrides proxy default", func(r *DeliveryRequest, c *storage.BackendConfig) {
			r.PreferMode = store.DeliveryDirect
			c.DeliveryPolicy = storage.DeliveryProxyPreferred
		}, store.DeliveryDirect},
		{"cached object requires proxy", func(r *DeliveryRequest, _ *storage.BackendConfig) {
			r.File.SyncState = store.FileSyncCached
		}, store.DeliveryProxy},
		{"disabled presigning requires proxy", func(_ *DeliveryRequest, c *storage.BackendConfig) {
			c.Object.DirectDownloadEnabled = false
		}, store.DeliveryProxy},
		{"plaintext policy overrides direct request", func(r *DeliveryRequest, c *storage.BackendConfig) {
			r.PreferMode = store.DeliveryDirect
			c.DeliveryPolicy = storage.DeliveryProxyDecryptOnly
		}, store.DeliveryProxyDecrypt},
		{"missing client key requires plaintext", func(r *DeliveryRequest, _ *storage.BackendConfig) {
			r.ClientPublicKey = " "
		}, store.DeliveryProxyDecrypt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := DeliveryRequest{Purpose: store.PurposeDownload, ClientPublicKey: "present", File: store.File{SizePlain: limit}}
			config := storage.BackendConfig{
				Driver:         storage.DriverObject,
				DeliveryPolicy: storage.DeliveryDirectPreferred,
				Object:         &storage.ObjectConfig{DirectDownloadEnabled: true, EndpointPublic: "https://cos.example"},
			}
			if tc.change != nil {
				tc.change(&req, &config)
			}
			if got := selectDeliveryMode(req, config, limit); got != tc.want {
				t.Fatalf("selectDeliveryMode() = %q, want %q", got, tc.want)
			}
		})
	}
}
