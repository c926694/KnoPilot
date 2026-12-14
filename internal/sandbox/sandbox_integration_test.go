package sandbox_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/chenpeng/knopilot/internal/handler"
	"github.com/chenpeng/knopilot/internal/middleware"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/pkg/auth"
	"github.com/chenpeng/knopilot/internal/pkg/db"
	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/chenpeng/knopilot/internal/sandbox"
)

func TestSandboxHTTPPostgres(t *testing.T) {
	ctx := t.Context()
	pool, err := db.Open(ctx, "postgres://knopilot:knopilot@127.0.0.1:28432/knopilot?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	chats := repository.NewChatRepository(pool)
	repo := repository.NewSandboxRepository(pool)
	s := sandbox.Scope{TenantID: uuid.NewString(), UserID: uuid.NewString(), SessionID: uuid.NewString()}
	_, err = chats.Create(ctx, model.ChatSession{ID: s.SessionID, TenantID: s.TenantID, UserID: s.UserID, Title: "沙箱测试", KBIDs: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := repo.DeleteBySession(ctx, s.TenantID, s.SessionID); err != nil {
			t.Error(err)
		}
		if err := chats.Delete(ctx, s.TenantID, s.UserID, s.SessionID); err != nil {
			t.Error(err)
		}
	}()
	mgr := sandbox.NewManager(t.TempDir(), repo)
	jwt := auth.NewJWT(uuid.NewString(), time.Hour)
	router := gin.New()
	handler.RegisterSandboxRoutes(router.Group("/api/v1", middleware.Authenticate(jwt)), mgr, chats)
	server := httptest.NewServer(router)
	defer server.Close()
	token := func(tenant, user string) string {
		t.Helper()
		value, err := jwt.Sign(model.User{ID: user, TenantID: tenant, Username: "sandbox", Role: "user"})
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	owner := token(s.TenantID, s.UserID)
	otherTenant := uuid.NewString()
	other := token(otherTenant, s.UserID)
	request := func(jwt, method, path, body string, status int) string {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, server.URL+"/api/v1/sessions/"+s.SessionID+"/sandbox"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if jwt != "" {
			req.Header.Set("Authorization", "Bearer "+jwt)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != status {
			t.Fatal(method, path, resp.StatusCode, string(data), err)
		}
		return string(data)
	}
	request("", "GET", "/files", "", 401)
	request(token(s.TenantID, uuid.NewString()), "GET", "/files", "", 404)
	request(other, "POST", "/exec", `{"command":"pwd"}`, 404)
	if _, err := mgr.WriteFile(ctx, s, "file", "hello", false); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.EditFile(ctx, s, "file", "hello", "world"); err != nil {
		t.Fatal(err)
	}
	response := request(owner, "POST", "/exec", `{"command":"cat file; printf result > output","timeout_sec":5}`, 200)
	if !strings.Contains(response, `"stdout":"world"`) {
		t.Fatal(response)
	}
	if data := request(owner, "GET", "/files", "", 200); !strings.Contains(data, `"path":"output"`) {
		t.Fatal(data)
	}
	if data := request(owner, "GET", "/files/content?path=output", "", 200); !strings.Contains(data, `"content":"result"`) {
		t.Fatal(data)
	}
	request(other, "GET", "/files/content?path=file", "", 404)
	request(other, "DELETE", "", "", 404)
	request(other, "GET", "/executions", "", 404)
	request(owner, "POST", "/exec", `{"command":"nohup echo"}`, 400)
	request(owner, "POST", "/exec", `{"command":"sleep 3","timeout_sec":1}`, 408)
	var log struct {
		Data []model.SandboxExecution `json:"data"`
	}
	if err := json.Unmarshal([]byte(request(owner, "GET", "/executions", "", 200)), &log); err != nil {
		t.Fatal(err)
	}
	if len(log.Data) != 5 || log.Data[0].Status != "timeout" || log.Data[1].Status != "blocked" || log.Data[2].StdoutPreview != "world" || log.Data[3].ToolName != "sandbox_edit" || log.Data[4].ToolName != "sandbox_write" {
		t.Fatal(log)
	}
	if rows, err := repo.ListBySession(ctx, otherTenant, s.SessionID, 10); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	request(owner, "DELETE", "", "", 200)
	request(owner, "GET", "/files/content?path=file", "", 404)
}
