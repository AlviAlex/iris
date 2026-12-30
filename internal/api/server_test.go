package api_test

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

func setupAPITestServer(t *testing.T, maxBytes int64) *httptest.Server {
	t.Helper()
	tmp := t.TempDir()
	store, err := storage.NewLocalStore(filepath.Join(tmp, "objects"))
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Open(filepath.Join(tmp, "iris.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cat.Close() })

	gw := gateway.New(store, cat)
	srv := api.NewServer(gw, maxBytes)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func TestLogicalObjectAPIPutHeadListRangeAndDelete(t *testing.T) {
	ts := setupAPITestServer(t, 1<<20)

	// 1. PUT genuine binary identity object -> 201 Created
	identityPayload := []byte("\x00\x01\x02\x03456789ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	putReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/objects?filename=alpha.bin&logical_key=ns/alpha&mode=none", bytes.NewReader(identityPayload))
	putReq.Header.Set("Content-Type", "application/octet-stream")
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatal(err)
	}
	var alpha manifest.ObjectSummary
	_ = json.NewDecoder(putResp.Body).Decode(&alpha)
	putResp.Body.Close()
	if putResp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT expected 201, got %d", putResp.StatusCode)
	}

	// 2. HEAD on identity object returns metadata headers, Accept-Ranges: bytes, and 0 body bytes
	headReq, _ := http.NewRequest(http.MethodHead, ts.URL+"/api/v1/objects/"+alpha.LogicalObject.ID, nil)
	headResp, err := http.DefaultClient.Do(headReq)
	if err != nil {
		t.Fatal(err)
	}
	headBody, _ := io.ReadAll(headResp.Body)
	headResp.Body.Close()
	if headResp.StatusCode != http.StatusOK || len(headBody) != 0 {
		t.Fatalf("HEAD failed: status=%d bodyLen=%d", headResp.StatusCode, len(headBody))
	}
	if headResp.Header.Get("Accept-Ranges") != "bytes" {
		t.Fatalf("expected Accept-Ranges: bytes for identity, got %q", headResp.Header.Get("Accept-Ranges"))
	}
	if headResp.Header.Get("X-IRIS-Original-SHA256") != alpha.ActiveRepresentation.OriginalSHA256 {
		t.Fatalf("HEAD SHA header mismatch")
	}

	// 3. Range GET on identity object returns 206 Partial Content with exact slice
	rangeReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/objects/"+alpha.LogicalObject.ID, nil)
	rangeReq.Header.Set("Range", "bytes=10-15")
	rangeResp, err := http.DefaultClient.Do(rangeReq)
	if err != nil {
		t.Fatal(err)
	}
	sliceBytes, _ := io.ReadAll(rangeResp.Body)
	rangeResp.Body.Close()
	if rangeResp.StatusCode != http.StatusPartialContent || string(sliceBytes) != "ABCDEF" {
		t.Fatalf("identity Range GET failed: status=%d body=%q", rangeResp.StatusCode, string(sliceBytes))
	}

	// 4. PUT compressed text object -> HEAD reports Accept-Ranges: none, Range GET returns 416
	textPayload := []byte(strings.Repeat("IRIS M4 API test row\n", 100))
	textPut, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/objects?filename=notes.txt&logical_key=ns/notes&mode=sync", bytes.NewReader(textPayload))
	textPut.Header.Set("Content-Type", "text/plain")
	textResp, err := http.DefaultClient.Do(textPut)
	if err != nil {
		t.Fatal(err)
	}
	var notes manifest.ObjectSummary
	_ = json.NewDecoder(textResp.Body).Decode(&notes)
	textResp.Body.Close()

	headText, _ := http.NewRequest(http.MethodHead, ts.URL+"/api/v1/objects/"+notes.LogicalObject.ID, nil)
	headTextResp, _ := http.DefaultClient.Do(headText)
	headTextResp.Body.Close()
	if headTextResp.Header.Get("Accept-Ranges") != "none" {
		t.Fatalf("expected Accept-Ranges: none for transformed object, got %q", headTextResp.Header.Get("Accept-Ranges"))
	}

	trRangeReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/objects/"+notes.LogicalObject.ID, nil)
	trRangeReq.Header.Set("Range", "bytes=0-10")
	trRangeResp, _ := http.DefaultClient.Do(trRangeReq)
	trRangeResp.Body.Close()
	if trRangeResp.StatusCode != http.StatusRequestedRangeNotSatisfiable || trRangeResp.Header.Get("X-IRIS-Range-Unsupported") != "true" {
		t.Fatalf("expected 416 + X-IRIS-Range-Unsupported=true, got status=%d hdr=%q", trRangeResp.StatusCode, trRangeResp.Header.Get("X-IRIS-Range-Unsupported"))
	}

	// 5. LIST with ?prefix= and ?format= filters
	listResp, _ := http.Get(ts.URL + "/api/v1/objects?prefix=ns/&format=txt")
	var listBody struct {
		Objects []manifest.ObjectSummary `json:"objects"`
		Count   int                      `json:"count"`
	}
	_ = json.NewDecoder(listResp.Body).Decode(&listBody)
	listResp.Body.Close()
	if listBody.Count != 1 || listBody.Objects[0].LogicalObject.ID != notes.LogicalObject.ID {
		t.Fatalf("filtered LIST unexpected: %+v", listBody)
	}

	// 6. DELETE removes object -> subsequent HEAD/GET returns 404
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/objects/"+notes.LogicalObject.ID, nil)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE expected 200, got %d", delResp.StatusCode)
	}

	afterGet, _ := http.Get(ts.URL + "/api/v1/objects/" + notes.LogicalObject.ID)
	afterGet.Body.Close()
	if afterGet.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 after DELETE, got %d", afterGet.StatusCode)
	}
}
