package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testCIDeployKey = "upl_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

type ciZipFixture struct {
	path    string
	content string
}

func writeCIArchive(t *testing.T, entries ...ciZipFixture) string {
	t.Helper()
	archive := filepath.Join(t.TempDir(), "docs.zip")
	file, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	bundle := zip.NewWriter(file)
	for _, entry := range entries {
		w, err := bundle.Create(entry.path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, entry.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := bundle.Close(); err != nil {
		t.Fatal(err)
	}
	return archive
}

func testCIArchive(t *testing.T) string {
	t.Helper()
	return writeCIArchive(t, ciZipFixture{"index.html", "article"}, ciZipFixture{"assets/a b.txt", ""})
}

func testCITarget(server *httptest.Server) ciUploadTarget {
	return ciUploadTarget{endpoint: server.URL, projectID: "proj_test", key: testCIDeployKey, requestID: "gh-1-2"}
}

func TestCIUploadMerge(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "a +&b.zip")
	if err := os.Rename(testCIArchive(t), archive); err != nil {
		t.Fatal(err)
	}
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	zipBytes := read(archive)
	t.Setenv("PUBLICAR_PROJECT_ID", "proj_test")
	t.Setenv("PUBLICAR_DEPLOY_KEY", testCIDeployKey)
	t.Setenv("GITHUB_RUN_ID", "1")
	t.Setenv("GITHUB_RUN_ATTEMPT", "2")
	t.Setenv("GITHUB_SHA", "abc")
	const complete = `{"ok":true,"revision_id":"rev_test","files":8,"entry_path":"existing.html","url":"https://publicar.example/"}`
	const minimal = `{"ok":true,"revision_id":"rev_test"}`
	for _, tc := range []struct {
		name       string
		status     int
		body       string
		wantResult string
	}{
		{"merge", 200, complete, complete},
		{"retry", 502, minimal, `{"ok":true,"revision_id":"rev_test","files":null,"entry_path":"","url":null}`},
		{"unauthorized", 401, testCIDeployKey, ""},
		{"forbidden", 403, testCIDeployKey, ""},
		{"conflict", 409, testCIDeployKey, ""},
		{"too large", 413, testCIDeployKey, ""},
		{"unexpected status", 202, complete, ""},
		{"not ok", 200, `{"ok":false,"revision_id":"rev_test"}`, ""},
		{"missing revision", 200, `{"ok":true}`, ""},
		{"invalid revision", 200, `{"ok":true,"revision_id":"other"}`, ""},
		{"empty suffix", 200, `{"ok":true,"revision_id":"rev_"}`, ""},
		{"newline", 200, `{"ok":true,"revision_id":"rev_x\ny"}`, ""},
		{"files key", 200, `{"ok":true,"revision_id":"rev_x","files":["` + testCIDeployKey + `"]}`, ""},
		{"entry key", 200, `{"ok":true,"revision_id":"rev_x","entry_path":"` + testCIDeployKey + `.html"}`, ""},
		{"url key", 200, `{"ok":true,"revision_id":"rev_x","url":"https://example.org/` + testCIDeployKey + `"}`, ""},
		{"reflected key", 200, `{"ok":true,"revision_id":"rev_` + testCIDeployKey + `"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.RequestURI != "/api/v1/projects/proj_test/deploy?name=a+%2B%26b.zip&merge=1" {
					t.Error("unexpected merge request")
				}
				if r.Header.Get("Authorization") != "Bearer "+testCIDeployKey || r.Header.Get("Idempotency-Key") != "gh-1-2" ||
					r.Header.Get("Content-Type") != "application/zip" || r.Header.Get("Accept-Encoding") != "identity" ||
					r.UserAgent() != "publicar-uploader/1.0 (+https://github.com/u-ichi/agent-plugins)" {
					t.Error("unexpected merge headers")
				}
				if body, err := io.ReadAll(r.Body); err != nil || !bytes.Equal(body, zipBytes) {
					t.Error("body differs from ZIP")
				}
				if calls.Add(1) == 1 {
					w.WriteHeader(tc.status)
				} else {
					w.WriteHeader(201)
				}
				io.WriteString(w, tc.body)
			}))
			defer server.Close()
			t.Setenv("PUBLICAR_ENDPOINT", server.URL)
			dir := t.TempDir()
			t.Setenv("GITHUB_STEP_SUMMARY", filepath.Join(dir, "summary"))
			result := filepath.Join(dir, "result.json")
			capture := func(name string) *os.File {
				f, err := os.Create(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { f.Close() })
				return f
			}
			stdout, stderr := capture("stdout"), capture("stderr")
			out, errs, transport := os.Stdout, os.Stderr, http.DefaultTransport
			defer func() { os.Stdout, os.Stderr, http.DefaultTransport = out, errs, transport }()
			os.Stdout, os.Stderr, http.DefaultTransport = stdout, stderr, server.Client().Transport
			code := runCIUpload([]string{"--merge", "--archive", archive, "--result", result})
			wantCalls := int32(1)
			if tc.status == 502 {
				wantCalls = 2
			}
			if calls.Load() != wantCalls {
				t.Errorf("requests = %d, want %d", calls.Load(), wantCalls)
			}
			output, message := string(read(stdout.Name())), string(read(stderr.Name()))
			if strings.Contains(output+message, testCIDeployKey) {
				t.Fatal("deploy key exposed")
			}
			if tc.wantResult == "" {
				if _, err := os.Stat(result); !os.IsNotExist(err) {
					t.Error("saved a rejected result")
				}
				if code != 1 || output != "" || message == "" {
					t.Error("expected failure with stderr only")
				}
				if tc.status == 413 && !strings.Contains(message, "ZIP の容量またはファイル数が上限を超えています") {
					t.Error("missing ZIP limit error")
				}
				return
			}
			if code != 0 || output != "published_revision=rev_test\n" || message != "" ||
				string(read(result)) != tc.wantResult+"\n" || string(read(os.Getenv("GITHUB_STEP_SUMMARY"))) != "source_commit=abc\n\nrevision=rev_test\n" {
				t.Error("unexpected merge result")
			}
		})
	}
}

func TestCIUploadOnlyMergeAllowsAssetsWithoutHTML(t *testing.T) {
	archive := writeCIArchive(t, ciZipFixture{"style.css", "body{}"})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("merge") != "1" {
			t.Error("sent assets without HTML in replacement mode")
		}
		io.WriteString(w, `{"ok":true,"revision_id":"rev_test"}`)
	}))
	defer server.Close()
	target := testCITarget(server)
	if _, err := uploadCISite(archive, target, server.Client().Transport); err == nil {
		t.Error("accepted replacement without HTML")
	}
	target.merge = true
	if _, err := uploadCISite(archive, target, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
}

func TestCIUploadRejectsKeyInCompleteResponse(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("stage") == "start" {
			io.WriteString(w, `{"ok":true,"revision_id":"rev_test"}`)
			return
		}
		escaped := strings.Replace(testCIDeployKey, "u", `\u0075`, 1)
		io.WriteString(w, `{"ok":true,"revision_id":"rev_test","files":2,"entry_path":"index.html","url":"https://example.org/`+escaped+`"}`)
	}))
	defer server.Close()
	if _, err := uploadCISite(testCIArchive(t), testCITarget(server), server.Client().Transport); err == nil {
		t.Error("accepted key in completed URL")
	}
}

func TestCIUploadDeadlineDuringLastAttempt(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 4 {
			w.WriteHeader(502)
			return
		}
		<-r.Context().Done()
	}))
	defer server.Close()
	req, err := http.NewRequest(http.MethodPost, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
	defer cancel()
	if _, err := sendCIUpload(ctx, server.Client().Transport, req, "merge"); err != errCIUploadDeadline || calls.Load() != 4 {
		t.Errorf("attempts = %d, error = %v", calls.Load(), err)
	}
}

func TestCIUploadMergeRejectsInvalidArchivesBeforeSending(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("sent an invalid archive")
		w.WriteHeader(400)
	}))
	defer server.Close()
	target := testCITarget(server)
	target.merge = true
	wrongName := filepath.Join(t.TempDir(), "docs.zip.txt")
	if err := os.Rename(testCIArchive(t), wrongName); err != nil {
		t.Fatal(err)
	}
	upper := filepath.Join(t.TempDir(), "docs.ZIP")
	if err := os.Rename(testCIArchive(t), upper); err != nil {
		t.Fatal(err)
	}
	oversized := filepath.Join(t.TempDir(), "oversized.zip")
	data, err := os.ReadFile(testCIArchive(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oversized, append(make([]byte, 20<<20), data...), 0600); err != nil {
		t.Fatal(err)
	}
	var tooMany, tooLarge []ciZipFixture
	for i := 0; i < 201; i++ {
		tooMany = append(tooMany, ciZipFixture{fmt.Sprintf("%d.css", i), ""})
	}
	chunk := strings.Repeat("a", 5<<20)
	for i := 0; i < 5; i++ {
		tooLarge = append(tooLarge, ciZipFixture{fmt.Sprintf("%d.css", i), chunk})
	}
	for _, archive := range []string{
		wrongName, upper, oversized,
		writeCIArchive(t, ciZipFixture{"../index.html", "article"}),
		writeCIArchive(t, tooMany...),
		writeCIArchive(t, tooLarge...),
		writeCIArchive(t, ciZipFixture{"style.css", chunk + "a"}),
	} {
		if _, err := uploadCISite(archive, target, server.Client().Transport); err == nil {
			t.Error("accepted an invalid archive")
		}
	}
}

func TestCIUploadSendsRawFilesWithOneRequestIDAndRetriesTransientErrors(t *testing.T) {
	t.Parallel()
	archive := testCIArchive(t)
	const manifest = `{"files":[{"path":"index.html","size_bytes":7,"content_hash":"hDk63YxInTNWk2Dv0by19w7VoiQIEn0kHHUeXqNF63w"},{"path":"assets/a b.txt","size_bytes":0,"content_hash":"47DEQpj8HBSa-_TImW-5JCeuQeRkm5NMpJWZG3hSuFU"}]}`
	const completed = `{"ok":true,"revision_id":"rev_test","files":2,"entry_path":"index.html","url":"https://publicar.example/articles/"}`

	type uploadRequest struct {
		query, contentType, body string
	}
	requests := make(chan uploadRequest, 16)
	var fileAttempts atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/projects/proj_test/deploy" {
			t.Error("unexpected deploy method or path")
		}
		if r.Header.Get("Idempotency-Key") != "gh-1-2" || r.Header.Get("Authorization") != "Bearer "+testCIDeployKey ||
			!strings.HasPrefix(r.UserAgent(), "publicar-uploader/") {
			t.Error("unexpected deploy headers")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		requests <- uploadRequest{r.URL.RawQuery, r.Header.Get("Content-Type"), string(body)}
		switch r.URL.Query().Get("stage") {
		case "start":
			io.WriteString(w, `{"revision_id":"rev_test","status":"uploading"}`)
		case "file":
			if fileAttempts.Add(1) == 1 {
				http.Error(w, "private response", http.StatusServiceUnavailable)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "path": r.URL.Query().Get("path")})
		case "complete":
			io.WriteString(w, completed)
		}
	}))
	defer server.Close()

	result, err := uploadCISite(archive, testCITarget(server), server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != completed {
		t.Errorf("result = %s, want %s", encoded, completed)
	}
	var got []uploadRequest
	for len(requests) > 0 {
		got = append(got, <-requests)
	}
	want := []uploadRequest{
		{"stage=start", "application/json", manifest},
		{"stage=file&path=index.html", "application/octet-stream", "article"},
		{"stage=file&path=index.html", "application/octet-stream", "article"},
		{"stage=file&path=assets%2Fa+b.txt", "application/octet-stream", ""},
		{"stage=complete", "application/octet-stream", ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("requests = %#v, want %#v", got, want)
	}
}

func TestCIUploadDoesNotFollowRedirectsOrRetryAuthorizationOrConflictErrors(t *testing.T) {
	archive := testCIArchive(t)
	for _, status := range []int{302, 401, 403, 409, 410} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path == "/redirect" {
					t.Error("followed redirect")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set("Location", "/redirect")
				http.Error(w, "secret-reflection", status)
			}))
			defer server.Close()

			_, err := uploadCISite(archive, testCITarget(server), server.Client().Transport)
			if want := fmt.Sprintf("publicar start: HTTP %d", status); err == nil || err.Error() != want {
				t.Errorf("expected the status-only error %q", want)
			}
			if got := calls.Load(); got != 1 {
				t.Errorf("requests = %d, want 1", got)
			}
		})
	}
}

func TestCIUploadRejectsUnsafeZIPPathsBeforeNetworkAccess(t *testing.T) {
	archive := writeCIArchive(t, ciZipFixture{"../index.html", "article"})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("made a request for an unsafe ZIP path")
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()

	_, err := uploadCISite(archive, testCITarget(server), server.Client().Transport)
	if err == nil || err.Error() != "ZIPに不正なファイルパスがあります" {
		t.Errorf("unexpected ZIP validation result: %v", err)
	}
}

func TestCIUploadMasksInvalidHTTPResponsesAndRejectsMalformedKeysWithoutEchoingThem(t *testing.T) {
	t.Parallel()
	archive := testCIArchive(t)
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		conn, buffer, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		buffer.WriteString("HTTP/1.1 SYNTHETIC_RESPONSE_MARKER\r\n\r\n")
		if err := buffer.Flush(); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()

	target := testCITarget(server)
	_, err := uploadCISite(archive, target, server.Client().Transport)
	if err == nil || err.Error() != "publicar start: 通信に失敗しました" {
		t.Error("expected a masked communication error")
	}
	if got := calls.Load(); got != 4 {
		t.Errorf("requests = %d, want 4", got)
	}
	target.key = "malformed-secret\n"
	_, err = uploadCISite(archive, target, server.Client().Transport)
	if err == nil || err.Error() != "プロジェクト、要求ID、キーの設定を確認してください" {
		t.Error("expected a masked key validation error")
	}
	if got := calls.Load(); got != 4 {
		t.Errorf("requests after invalid key = %d, want 4", got)
	}
}
