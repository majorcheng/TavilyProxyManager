package httpserver

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"tavily-proxy/server/internal/config"
	"tavily-proxy/server/internal/db"
	"tavily-proxy/server/internal/models"
	"tavily-proxy/server/internal/services"
)

// 模拟 HAProxy（bind ":::port v4v6" + option forwardfor）转发的 MCP 工具调用：
// 日志记录 X-Forwarded-For 中的来源 IP，并忽略客户端自带的内部请求头。
func TestMCPToolCall_LogsForwardedClientIP(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name      string
		stateless bool
	}{{"stateless", true}, {"stateful", false}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			entry := callMCPSearchAndReadLog(t, tc.stateless, map[string]string{
				"X-Forwarded-For":          "::ffff:203.0.113.7",
				"X-Tavily-Proxy-Client-IP": "198.51.100.9",
			})
			if entry.ClientIP != "203.0.113.7" {
				t.Fatalf("unexpected client ip: got %q want %q", entry.ClientIP, "203.0.113.7")
			}
		})
	}
}

func callMCPSearchAndReadLog(t *testing.T, stateless bool, headers map[string]string) models.RequestLog {
	t.Helper()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[]}`))
	}))
	t.Cleanup(upstream.Close)

	database, err := db.Open(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatalf("db open: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("db handle: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	master := services.NewMasterKeyService(database, logger)
	if err := master.LoadOrCreate(ctx); err != nil {
		t.Fatalf("master key init: %v", err)
	}
	keys := services.NewKeyService(database, logger)
	if _, err := keys.Create(ctx, "tvly-pool-1234567890abcdef", "pool", 1000); err != nil {
		t.Fatalf("create key: %v", err)
	}
	logs := services.NewLogService(database, logger)
	proxy := services.NewTavilyProxy(upstream.URL, 5*time.Second, keys, logs, nil, logger)

	server := httptest.NewServer(NewRouter(Dependencies{
		Config:           config.Config{MCPStateless: stateless, MCPSessionTTL: time.Minute},
		MasterKeyService: master,
		TavilyProxy:      proxy,
	}))
	t.Cleanup(server.Close)

	headers["Authorization"] = "Bearer " + master.Get()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   server.URL + "/mcp",
		HTTPClient: &http.Client{Transport: headerRoundTripper(headers)},
		MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatalf("connect mcp client: %v", err)
	}
	defer session.Close()

	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "tavily-search",
		Arguments: map[string]any{"query": "client ip"},
	})
	if err != nil {
		t.Fatalf("call tool: %v", err)
	}
	if res.IsError {
		t.Fatalf("expected success, got error result: %+v", res)
	}

	var entry models.RequestLog
	if err := database.WithContext(ctx).First(&entry).Error; err != nil {
		t.Fatalf("read request log: %v", err)
	}
	return entry
}

type headerRoundTripper map[string]string

func (h headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	for k, v := range h {
		req.Header.Set(k, v)
	}
	return http.DefaultTransport.RoundTrip(req)
}
