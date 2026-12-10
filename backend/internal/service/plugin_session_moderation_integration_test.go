package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pluginv1 "github.com/Wei-Shaw/sub2api/pkg/pluginapi/v1"
	"github.com/stretchr/testify/require"
)

func TestSessionModerationSignedProcess(t *testing.T) {
	path := os.Getenv("SUB2API_TEST_MODERATION_PACKAGE")
	if path == "" {
		t.Skip("set SUB2API_TEST_MODERATION_PACKAGE to exercise the signed plugin process")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	file, err := os.Open(path)
	require.NoError(t, err)
	defer file.Close()
	root := t.TempDir()
	cfg := testPluginConfig(root, false)
	cfg.Plugins.TrustedPublishers["Xwordsman-session-moderation"] = os.Getenv("SUB2API_TEST_MODERATION_PUBLIC_KEY")
	installer := NewPluginPackageInstaller(cfg, PluginHostInfo{Version: "0.2.28", BuildType: "release"})
	installation, err := installer.Install(ctx, file, nil)
	require.NoError(t, err)
	require.Equal(t, PluginSignatureTrusted, installation.SignatureStatus)
	for _, path := range []string{"index.html", "moderation.js", "moderation.css"} {
		require.FileExists(t, filepath.Join(installation.InstallPath, "ui", path))
	}
	sockets := filepath.Join(root, "runtime")
	require.NoError(t, os.MkdirAll(sockets, 0o700))
	runtime, err := startPluginRuntime(ctx, installation, 15*time.Second, sockets, nil)
	require.NoError(t, err)
	defer runtime.kill()

	reviewer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"{\"violation\":true,\"category\":\"jailbreak\",\"reason\":\"fixture\"}"}}]}`)
	}))
	defer reviewer.Close()
	settings, err := json.Marshal(map[string]any{"enabled": true, "api_base_url": reviewer.URL, "model": "fixture", "action": "block_after", "block_threshold": 2, "check_every": 1, "synchronous": true})
	require.NoError(t, err)
	require.NoError(t, runtime.validateAndApplyConfig(ctx, settings))
	require.Error(t, runtime.validateAndApplyConfig(ctx, []byte(`{"action":"invalid"}`)))
	request := pluginv1.ModerationRequest{UserID: 1, SessionKey: "1:s:" + strings.Repeat("a", 24), Path: "/v1/chat/completions", Excerpt: "user: fixture", RequestID: "test-run"}
	first, err := runtime.transport.CheckModeration(ctx, request)
	require.NoError(t, err)
	require.False(t, first.Block)
	require.NotEmpty(t, first.Annotation)
	second, err := runtime.transport.CheckModeration(ctx, request)
	require.NoError(t, err)
	require.True(t, second.Block)
	require.Contains(t, second.Message, "test-run")
	for _, excerpts := range []bool{false, true} {
		response, err := runtime.transport.ModerationAdmin(ctx, pluginv1.ModerationAdminRequest{Operation: "records", Excerpts: excerpts, Payload: json.RawMessage(`{"page_size":25}`)})
		require.NoError(t, err)
		var records struct {
			Total int `json:"total"`
			Items []struct {
				Blocked bool   `json:"session_blocked"`
				Excerpt string `json:"excerpt"`
			} `json:"items"`
		}
		require.NoError(t, json.Unmarshal(response, &records))
		require.Equal(t, 2, records.Total)
		require.Len(t, records.Items, 2)
		require.True(t, records.Items[0].Blocked)
		require.Equal(t, excerpts, records.Items[0].Excerpt != "")
	}
	unblock, err := json.Marshal(map[string]string{"session_key": request.SessionKey})
	require.NoError(t, err)
	_, err = runtime.transport.ModerationAdmin(ctx, pluginv1.ModerationAdminRequest{Operation: "unblock", Payload: unblock})
	require.NoError(t, err)
	third, err := runtime.transport.CheckModeration(ctx, request)
	require.NoError(t, err)
	require.False(t, third.Block)
}
