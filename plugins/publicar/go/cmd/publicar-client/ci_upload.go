package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	ciProjectIDPattern = regexp.MustCompile(`^proj_[A-Za-z0-9_-]+$`)
	ciRequestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	ciDeployKeyPattern = regexp.MustCompile(`^upl_[A-Za-z0-9_-]{43}$`)
	ciRevisionPattern  = regexp.MustCompile(`^rev_[A-Za-z0-9_-]+$`)

	errCIUploadInput    = errors.New("送信ファイルまたは環境設定を確認してください")
	errCIUploadDeadline = errors.New("分割送信の実行期限を超えました。公開確定結果を確認してください")
)

type ciUploadTarget struct {
	endpoint  string
	projectID string
	key       string
	requestID string
	merge     bool
}

type ciUploadResult struct {
	OK         bool            `json:"ok"`
	RevisionID string          `json:"revision_id"`
	Files      json.RawMessage `json:"files"`
	EntryPath  string          `json:"entry_path"`
	URL        json.RawMessage `json:"url"`
}

func runCIUpload(args []string) int {
	flags := flag.NewFlagSet("publicar-client ci-upload", flag.ContinueOnError)
	archive := flags.String("archive", "tmp/publicar/docs.zip", "公開用ZIPのパス")
	merge := flags.Bool("merge", false, "ZIP内のファイルだけを上書き・追加する")
	resultPath := flags.String("result", "tmp/publicar/result.json", "公開結果JSONの保存先")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 {
		flags.Usage()
		return 2
	}

	endpoint, hasEndpoint := os.LookupEnv("PUBLICAR_ENDPOINT")
	projectID, hasProjectID := os.LookupEnv("PUBLICAR_PROJECT_ID")
	key, hasKey := os.LookupEnv("PUBLICAR_DEPLOY_KEY")
	runID, hasRunID := os.LookupEnv("GITHUB_RUN_ID")
	attempt, hasAttempt := os.LookupEnv("GITHUB_RUN_ATTEMPT")
	if !(hasEndpoint && hasProjectID && hasKey && hasRunID && hasAttempt) {
		fmt.Fprintln(os.Stderr, errCIUploadInput)
		return 1
	}
	target := ciUploadTarget{
		endpoint:  endpoint,
		projectID: projectID,
		key:       key,
		requestID: "gh-" + runID + "-" + attempt,
		merge:     *merge,
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	// Each attempt uses HTTP/1.1 on a new connection, as in urllib.request.
	transport.Protocols = new(http.Protocols)
	transport.Protocols.SetHTTP1(true)
	transport.DisableKeepAlives = true
	transport.DisableCompression = true
	result, err := uploadCISite(*archive, target, transport)
	if err == nil {
		err = saveCIUploadResult(*resultPath, result)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func saveCIUploadResult(path string, result ciUploadResult) error {
	var output bytes.Buffer
	encoder := json.NewEncoder(&output)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(result); err != nil {
		return errCIUploadInput
	}
	if err := os.MkdirAll(filepath.Dir(path), 0777); err != nil {
		return errCIUploadInput
	}
	if err := os.WriteFile(path, output.Bytes(), 0666); err != nil {
		return errCIUploadInput
	}
	if _, err := fmt.Fprintln(os.Stdout, "published_revision="+result.RevisionID); err != nil {
		return errCIUploadInput
	}
	if summaryPath := os.Getenv("GITHUB_STEP_SUMMARY"); summaryPath != "" {
		file, err := os.OpenFile(summaryPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0666)
		if err != nil {
			return errCIUploadInput
		}
		_, err = fmt.Fprintf(file, "source_commit=%s\n\nrevision=%s\n", os.Getenv("GITHUB_SHA"), result.RevisionID)
		closeErr := file.Close()
		if err != nil || closeErr != nil {
			return errCIUploadInput
		}
	}
	return nil
}

func uploadCISite(archive string, target ciUploadTarget, transport http.RoundTripper) (ciUploadResult, error) {
	endpoint, err := url.Parse(target.endpoint)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil ||
		endpoint.ForceQuery || endpoint.RawQuery != "" || strings.Contains(target.endpoint, "#") {
		return ciUploadResult{}, errors.New("PUBLICAR_ENDPOINTにはHTTPSの接続先を指定してください")
	}
	if !ciProjectIDPattern.MatchString(target.projectID) || !ciRequestIDPattern.MatchString(target.requestID) ||
		!ciDeployKeyPattern.MatchString(target.key) {
		return ciUploadResult{}, errors.New("プロジェクト、要求ID、キーの設定を確認してください")
	}
	file, err := os.Open(archive)
	if err != nil {
		return ciUploadResult{}, errCIUploadInput
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return ciUploadResult{}, errCIUploadInput
	}
	var source io.ReaderAt = file
	var zipBody []byte
	if target.merge {
		if !strings.HasSuffix(archive, ".zip") {
			return ciUploadResult{}, errCIUploadInput
		}
		if info.Size() > ciMaxTotalBytes {
			return ciUploadResult{}, errors.New("ZIP の容量またはファイル数が上限を超えています")
		}
		zipBody = make([]byte, info.Size())
		if _, err := io.ReadFull(file, zipBody); err != nil {
			return ciUploadResult{}, errCIUploadInput
		}
		source = bytes.NewReader(zipBody)
	}
	entries, paths, manifest, err := readCIArchive(source, info.Size(), target.merge)
	if err != nil {
		return ciUploadResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 14*time.Minute)
	defer cancel()

	deployURL := strings.TrimRight(endpoint.String(), "/") + "/api/v1/projects/" + target.projectID + "/deploy"
	send := func(stage string, body []byte, path string) (map[string]json.RawMessage, error) {
		requestURL := deployURL + "?stage=" + stage
		contentType := "application/octet-stream"
		switch stage {
		case "merge":
			requestURL = deployURL + "?name=" + url.QueryEscape(path) + "&merge=1"
			contentType = "application/zip"
		case "start":
			contentType = "application/json"
		case "file":
			requestURL += "&path=" + url.QueryEscape(path)
		}
		request, err := http.NewRequest(http.MethodPost, requestURL, bytes.NewReader(body))
		if err != nil {
			return nil, errCIUploadInput
		}
		request.Header.Set("Authorization", "Bearer "+target.key)
		request.Header.Set("Idempotency-Key", target.requestID)
		request.Header.Set("User-Agent", "publicar-uploader/1.0 (+https://github.com/u-ichi/agent-plugins)")
		request.Header.Set("Content-Type", contentType)
		request.Header.Set("Accept-Encoding", "identity")
		response, err := sendCIUpload(ctx, transport, request, stage)
		if err == nil && (stage == "merge" || stage == "complete") && ciResultContainsKey(response, target.key) {
			return nil, errCIUploadInput
		}
		return response, err
	}

	if target.merge {
		completed, err := send("merge", zipBody, filepath.Base(archive))
		if err == errCIUploadDeadline {
			return ciUploadResult{}, errors.New("ZIP送信の実行期限を超えました。公開確定結果を確認してください")
		}
		if err != nil {
			return ciUploadResult{}, err
		}
		var revision, entryPath string
		if string(completed["ok"]) != "true" || json.Unmarshal(completed["revision_id"], &revision) != nil ||
			!ciRevisionPattern.MatchString(revision) {
			return ciUploadResult{}, errors.New("publicarの公開確定結果が一致しません")
		}
		_ = json.Unmarshal(completed["entry_path"], &entryPath)
		return ciUploadResult{
			OK:         true,
			RevisionID: revision,
			Files:      completed["files"],
			EntryPath:  entryPath,
			URL:        completed["url"],
		}, nil
	}

	started, err := send("start", manifest, "")
	if err != nil {
		return ciUploadResult{}, err
	}
	var revision string
	if json.Unmarshal(started["revision_id"], &revision) != nil || !ciRevisionPattern.MatchString(revision) {
		return ciUploadResult{}, errors.New("publicarの更新IDを確認できませんでした")
	}
	var status string
	_ = json.Unmarshal(started["status"], &status)
	if status == "uploading" {
		for _, entry := range entries {
			saved, err := send("file", entry.content, entry.meta.Path)
			if err != nil {
				return ciUploadResult{}, err
			}
			var path string
			if string(saved["ok"]) != "true" || json.Unmarshal(saved["path"], &path) != nil || path != entry.meta.Path {
				return ciUploadResult{}, errors.New("ファイルの保存結果が一致しません")
			}
		}
	} else if string(started["ok"]) != "true" {
		return ciUploadResult{}, errors.New("publicarの送信開始結果を確認できませんでした")
	}

	completed, err := send("complete", nil, "")
	if err != nil {
		return ciUploadResult{}, err
	}
	var completedRevision, entryPath string
	var count float64
	_ = json.Unmarshal(completed["revision_id"], &completedRevision)
	_ = json.Unmarshal(completed["entry_path"], &entryPath)
	_ = json.Unmarshal(completed["files"], &count)
	if string(completed["files"]) == "true" {
		count = 1
	}
	if string(completed["ok"]) != "true" || completedRevision != revision ||
		count != float64(len(entries)) || !paths[entryPath] {
		return ciUploadResult{}, errors.New("publicarの公開確定結果が一致しません")
	}
	if completed["url"] == nil {
		return ciUploadResult{}, errCIUploadInput
	}
	return ciUploadResult{
		OK:         true,
		RevisionID: revision,
		Files:      completed["files"],
		EntryPath:  entryPath,
		URL:        completed["url"],
	}, nil
}

func ciResultContainsKey(response map[string]json.RawMessage, key string) bool {
	for _, field := range []string{"revision_id", "files", "entry_path", "url"} {
		decoder := json.NewDecoder(bytes.NewReader(response[field]))
		decoder.UseNumber()
		for {
			token, err := decoder.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				return true
			}
			if value, ok := token.(string); ok && strings.Contains(value, key) {
				return true
			}
		}
	}
	return false
}

func sendCIUpload(ctx context.Context, transport http.RoundTripper, request *http.Request, stage string) (map[string]json.RawMessage, error) {
	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			return nil, errCIUploadDeadline
		}
		attemptCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		outbound := request.WithContext(attemptCtx)
		if attempt > 0 && request.GetBody != nil {
			outbound.Body, _ = request.GetBody()
		}
		value, retry, err := receiveCIUploadResponse(transport, outbound, stage)
		cancel()
		if err != nil && ctx.Err() != nil {
			return nil, errCIUploadDeadline
		}
		if !retry || attempt == 3 {
			return value, err
		}
		timer := time.NewTimer(time.Second << attempt)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, errCIUploadDeadline
		case <-timer.C:
		}
	}
}

func receiveCIUploadResponse(transport http.RoundTripper, request *http.Request, stage string) (map[string]json.RawMessage, bool, error) {
	response, err := transport.RoundTrip(request)
	if err != nil {
		return nil, true, fmt.Errorf("publicar %s: 通信に失敗しました", stage)
	}
	defer response.Body.Close()
	success := response.StatusCode >= 200 && response.StatusCode < 300
	if stage == "merge" {
		success = response.StatusCode == http.StatusOK || response.StatusCode == http.StatusCreated
		if response.StatusCode == http.StatusRequestEntityTooLarge {
			return nil, false, errors.New("publicar merge: HTTP 413: ZIP の容量またはファイル数が上限を超えています")
		}
	}
	if !success {
		retry := false
		switch response.StatusCode {
		case 408, 429, 500, 502, 503, 504:
			retry = true
		}
		return nil, retry, fmt.Errorf("publicar %s: HTTP %d", stage, response.StatusCode)
	}
	const maxResponse = 64 * 1024
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponse+1))
	if err != nil {
		return nil, true, fmt.Errorf("publicar %s: 通信に失敗しました", stage)
	}
	if len(body) > maxResponse {
		return nil, false, errors.New("publicarの応答が上限を超えています")
	}
	body = bytes.TrimPrefix(body, []byte("\xef\xbb\xbf"))
	var value map[string]json.RawMessage
	if !utf8.Valid(body) || json.Unmarshal(body, &value) != nil || value == nil {
		return nil, true, fmt.Errorf("publicar %s: 応答を確認できませんでした", stage)
	}
	return value, false, nil
}
