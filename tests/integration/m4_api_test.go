package integration_test

import (
	"bytes"
	"encoding/json"
	"io"
	"iris/internal/api"
	"iris/internal/catalog"
	"iris/internal/gateway"
	"iris/internal/manifest"
	"iris/internal/storage"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestM4PutUpsertNonDestructiveAndDeletePhysicalCleanup(t *testing.T) {
	tmp := t.TempDir()
	objDir := filepath.Join(tmp, "objects")
	store, err := storage.NewLocalStore(objDir)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Open(filepath.Join(tmp, "iris.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer cat.Close()

	gw := gateway.New(store, cat)
	srv := api.NewServer(gw, 1024) // 1 KiB limit
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. PUT initial v1 object
	v1Payload := []byte(strings.Repeat("v1-data ", 20))
	req1, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/objects?filename=cfg.txt&logical_key=app/cfg&mode=sync", bytes.NewReader(v1Payload))
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatal(err)
	}
	var sum1 manifest.ObjectSummary
	_ = json.NewDecoder(resp1.Body).Decode(&sum1)
	resp1.Body.Close()
	if resp1.StatusCode != http.StatusCreated {
		t.Fatalf("PUT v1 expected 201, got %d", resp1.StatusCode)
	}

	// 2. Oversized PUT (> 1 KiB) with same logical_key fails (413) and leaves v1 intact
	bigPayload := bytes.Repeat([]byte("X"), 2048)
	reqBig, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/objects?filename=cfg.txt&logical_key=app/cfg&mode=sync", bytes.NewReader(bigPayload))
	respBig, err := http.DefaultClient.Do(reqBig)
	if err != nil {
		t.Fatal(err)
	}
	respBig.Body.Close()
	if respBig.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 on oversized PUT, got %d", respBig.StatusCode)
	}

	dlV1, _ := http.Get(ts.URL + "/api/v1/objects/" + sum1.LogicalObject.ID)
	gotV1, _ := io.ReadAll(dlV1.Body)
	dlV1.Body.Close()
	if !bytes.Equal(gotV1, v1Payload) {
		t.Fatal("failed oversized PUT damaged existing v1 object")
	}

	// 3. Valid PUT v2 upserts app/cfg cleanly and removes v1 physical files
	v2Payload := []byte(strings.Repeat("v2-updated ", 25))
	req2, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/objects?filename=cfg.txt&logical_key=app/cfg&mode=sync", bytes.NewReader(v2Payload))
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	var sum2 manifest.ObjectSummary
	_ = json.NewDecoder(resp2.Body).Decode(&sum2)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusCreated {
		t.Fatalf("PUT v2 expected 201, got %d", resp2.StatusCode)
	}

	// v1 ID should now be gone (404), v2 ID downloads exact v2 bytes
	oldGet, _ := http.Get(ts.URL + "/api/v1/objects/" + sum1.LogicalObject.ID)
	oldGet.Body.Close()
	if oldGet.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for replaced v1 ID, got %d", oldGet.StatusCode)
	}

	dlV2, _ := http.Get(ts.URL + "/api/v1/objects/" + sum2.LogicalObject.ID)
	gotV2, _ := io.ReadAll(dlV2.Body)
	dlV2.Body.Close()
	if !bytes.Equal(gotV2, v2Payload) {
		t.Fatal("PUT v2 downloaded bytes mismatch")
	}

	// 4. DELETE v2 -> all physical files under objDir must be cleaned up (0 files left)
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/objects/"+sum2.LogicalObject.ID, nil)
	delResp, _ := http.DefaultClient.Do(delReq)
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE v2 expected 200, got %d", delResp.StatusCode)
	}

	if n := countFiles(t, objDir); n != 0 {
		t.Fatalf("expected 0 physical files remaining after DELETE, found %d", n)
	}
}

