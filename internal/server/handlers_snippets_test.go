package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"testbench/internal/crypto"
	"testbench/internal/store"
)

func TestSnippetsCRUDAndBackupAndEvents(t *testing.T) {
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cipher, err := crypto.NewCipher(bytes.Repeat([]byte{0x42}, 32))
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	srv := New(st, cipher, nil, nil, nil, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Connect WS subscriber for snippets topic.
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/events?topics=snippets"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	defer conn.CloseNow()

	readSnippetEvent := func() []store.CommandSnippet {
		t.Helper()
		_, raw, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("read ws event: %v", err)
		}
		var env struct {
			Topic string `json:"topic"`
			Type  string `json:"type"`
			Data  struct {
				Snippets []store.CommandSnippet `json:"snippets"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("unmarshal ws event: %v", err)
		}
		if env.Topic != "snippets" || env.Type != "snapshot" {
			t.Fatalf("unexpected envelope: %+v", env)
		}
		return env.Data.Snippets
	}

	if initList := readSnippetEvent(); len(initList) != 0 {
		t.Fatalf("expected empty initial snippets, got %d", len(initList))
	}

	// 2. Create snippet via REST.
	createBody := `{"name":"GPU Status","category":"GPU","command":"nvidia-smi -l {{sec:2}}","description":"Watch GPU","tags":["gpu","monitor"],"send_enter":true,"pinned":true}`
	resp, err := http.Post(ts.URL+"/api/snippets", "application/json", strings.NewReader(createBody))
	if err != nil {
		t.Fatalf("create snippet req: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d", resp.StatusCode)
	}
	var created store.CommandSnippet
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatalf("decode created: %v", err)
	}
	if created.Name != "GPU Status" || !created.Pinned || !created.SendEnter {
		t.Fatalf("unexpected created snippet: %+v", created)
	}

	// WS should receive live snapshot with 1 snippet.
	if evList := readSnippetEvent(); len(evList) != 1 || evList[0].ID != created.ID {
		t.Fatalf("expected ws update with created snippet, got %+v", evList)
	}

	// 3. Touch usage.
	useResp, err := http.Post(ts.URL+"/api/snippets/"+created.ID+"/use", "application/json", nil)
	if err != nil {
		t.Fatalf("use snippet req: %v", err)
	}
	defer useResp.Body.Close()
	if useResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on use, got %d", useResp.StatusCode)
	}
	var used store.CommandSnippet
	if err := json.NewDecoder(useResp.Body).Decode(&used); err != nil {
		t.Fatalf("decode used: %v", err)
	}
	if used.UseCount != 1 {
		t.Fatalf("expected use_count=1, got %d", used.UseCount)
	}
	_ = readSnippetEvent()

	// 4. Update snippet.
	updReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/snippets/"+created.ID, strings.NewReader(`{"name":"GPU Watch","category":"GPU","command":"watch -n 1 nvidia-smi","send_enter":false,"pinned":false}`))
	updReq.Header.Set("Content-Type", "application/json")
	updResp, err := http.DefaultClient.Do(updReq)
	if err != nil {
		t.Fatalf("update req: %v", err)
	}
	defer updResp.Body.Close()
	if updResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on update, got %d", updResp.StatusCode)
	}
	_ = readSnippetEvent()

	// 5. Structural export must omit executable snippet command/description.
	expResp, err := http.Post(ts.URL+"/api/backup/export", "application/json", strings.NewReader(`{"include_secrets":false}`))
	if err != nil {
		t.Fatalf("export backup: %v", err)
	}
	defer expResp.Body.Close()
	if expResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 export, got %d", expResp.StatusCode)
	}
	var structRaw json.RawMessage
	if err := json.NewDecoder(expResp.Body).Decode(&structRaw); err != nil {
		t.Fatalf("decode backup: %v", err)
	}
	if bytes.Contains(structRaw, []byte("GPU Watch")) || bytes.Contains(structRaw, []byte("watch -n 1 nvidia-smi")) {
		t.Fatalf("structural backup must not contain snippet command/description, got %s", string(structRaw))
	}
	var structEnv backupFileEnvelope
	if err := json.Unmarshal(structRaw, &structEnv); err != nil {
		t.Fatalf("unmarshal structural envelope: %v", err)
	}
	if structEnv.Data == nil || len(structEnv.Data.Snippets) != 0 {
		t.Fatalf("expected structural backup to omit snippets, got %+v", structEnv.Data)
	}

	// 6. Encrypted full export is the only backup form that carries snippets.
	encResp, err := http.Post(ts.URL+"/api/backup/export", "application/json", strings.NewReader(`{"include_secrets":true,"passphrase":"snippet-backup-pass"}`))
	if err != nil {
		t.Fatalf("encrypted export: %v", err)
	}
	defer encResp.Body.Close()
	if encResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 encrypted export, got %d", encResp.StatusCode)
	}
	var encRaw json.RawMessage
	if err := json.NewDecoder(encResp.Body).Decode(&encRaw); err != nil {
		t.Fatalf("decode encrypted backup: %v", err)
	}
	var encEnv backupFileEnvelope
	if err := json.Unmarshal(encRaw, &encEnv); err != nil {
		t.Fatalf("unmarshal encrypted envelope: %v", err)
	}
	if !encEnv.IncludeSecrets || encEnv.CiphertextB64 == "" {
		t.Fatalf("expected encrypted envelope with ciphertext, got %+v", encEnv)
	}
	if bytes.Contains(encRaw, []byte("GPU Watch")) {
		t.Fatalf("encrypted backup must not expose plaintext snippet name")
	}

	// 7. Delete snippet, confirm structural import does not restore it, then
	// restore from the encrypted full backup.
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/snippets/"+created.ID, nil)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatalf("delete req: %v", err)
	}
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 delete, got %d", delResp.StatusCode)
	}
	_ = readSnippetEvent()

	structImpPayload, _ := json.Marshal(map[string]any{
		"backup":   structRaw,
		"mode":     "merge",
		"conflict": "skip",
	})
	structImpResp, err := http.Post(ts.URL+"/api/backup/import", "application/json", bytes.NewReader(structImpPayload))
	if err != nil {
		t.Fatalf("structural import: %v", err)
	}
	defer structImpResp.Body.Close()
	if structImpResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 structural import, got %d", structImpResp.StatusCode)
	}
	var structSummary store.ImportSummary
	if err := json.NewDecoder(structImpResp.Body).Decode(&structSummary); err != nil {
		t.Fatalf("decode structural summary: %v", err)
	}
	if structSummary.SnippetsImported != 0 {
		t.Fatalf("expected structural import to skip snippets, got %+v", structSummary)
	}
	if list, err := st.ListSnippets(context.Background()); err != nil || len(list) != 0 {
		t.Fatalf("expected no snippet after structural import, got %+v err=%v", list, err)
	}

	encImpPayload, _ := json.Marshal(map[string]any{
		"backup":     encRaw,
		"passphrase": "snippet-backup-pass",
		"mode":       "merge",
		"conflict":   "skip",
	})
	encImpResp, err := http.Post(ts.URL+"/api/backup/import", "application/json", bytes.NewReader(encImpPayload))
	if err != nil {
		t.Fatalf("encrypted import: %v", err)
	}
	defer encImpResp.Body.Close()
	if encImpResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 encrypted import, got %d", encImpResp.StatusCode)
	}
	var encSummary store.ImportSummary
	if err := json.NewDecoder(encImpResp.Body).Decode(&encSummary); err != nil {
		t.Fatalf("decode encrypted summary: %v", err)
	}
	if encSummary.SnippetsImported != 1 {
		t.Fatalf("expected snippets_imported=1, got %+v", encSummary)
	}

	list, err := st.ListSnippets(context.Background())
	if err != nil || len(list) != 1 || list[0].Name != "GPU Watch" {
		t.Fatalf("expected restored snippet, got %+v err=%v", list, err)
	}
}
