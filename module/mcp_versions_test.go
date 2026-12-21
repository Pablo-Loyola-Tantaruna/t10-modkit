package module

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tactenai/t10-modkit/mcpserver"
)

// current sends one request as a client of MCP 2026-07-28 does.
func current(t *testing.T, m *Module, token, method, name, params string) (int, map[string]any) {
	t.Helper()
	r := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"`+method+`","params":{`+params+
		`"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`))
	r.Header.Set(mcpserver.HeaderVersion, mcpserver.Current)
	r.Header.Set(mcpserver.HeaderMethod, method)
	if name != "" {
		r.Header.Set(mcpserver.HeaderName, name)
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	mux := http.NewServeMux()
	m.Register(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

// Every client sees the same tools, in the same order, whatever its version.
func TestToolsAreTheSameInEveryVersion(t *testing.T) {
	m := withOntology(Fake{Caller: admin})
	_, old := serve(t, m, "POST", "/mcp", "", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	code, list := current(t, m, "", "tools/list", "", "")
	result := list["result"].(map[string]any)
	was, is := fmtJSON(old["result"].(map[string]any)["tools"]), fmtJSON(result["tools"])
	if code != 200 || was != is || !strings.Contains(is, "t10/ontology") {
		t.Errorf("the lists differ: %d\n%s\n%s", code, was, is)
	}
	if result["resultType"] != "complete" || result["cacheScope"] != "private" {
		t.Errorf("list: %v", result)
	}
}

func TestCallsInTheCurrentVersion(t *testing.T) {
	m := withOntology(Fake{Caller: admin})
	get := `"name":"crm_get","arguments":{"ref":"crm:note:n1"},`
	if code, _ := current(t, m, "", "tools/call", "crm_get", get); code != http.StatusUnauthorized {
		t.Errorf("no token: %d", code)
	}
	if code, out := current(t, m, "agent", "tools/call", "crm_echo", get); code != http.StatusBadRequest || !strings.Contains(fmtJSON(out), "-32020") {
		t.Errorf("a header naming another tool: %d %v", code, out)
	}
	if code, out := current(t, m, "agent", "tools/call", "crm_get", get); code != 200 || !strings.Contains(fmtJSON(out), "First") {
		t.Errorf("crm_get: %d %v", code, out)
	}
}
