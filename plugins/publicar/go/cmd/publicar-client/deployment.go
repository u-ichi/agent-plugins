package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type projectIdentity struct {
	ID    json.RawMessage `json:"id"`
	Alias json.RawMessage `json:"alias,omitempty"`
}

type deployedSite struct {
	Project    projectIdentity `json:"project"`
	URL        json.RawMessage `json:"url"`
	LocalDir   string          `json:"localDir"`
	SourceKind string          `json:"sourceKind"`
}

type createdProject struct {
	ID       json.RawMessage `json:"id"`
	Alias    json.RawMessage `json:"alias"`
	URL      json.RawMessage `json:"url"`
	Endpoint string          `json:"endpoint"`
}

func deployArtifact(repo deployRepo, endpoint string, options deployOptions, create bool) (string, *deployedSite, error) {
	name := filepath.Base(repo.artifact)
	ext := filepath.Ext(name)
	if ext == name {
		ext = ""
	}
	var contentType, sourceKind, query string
	switch strings.ToLower(ext) {
	case ".html", ".htm":
		contentType, sourceKind, query = "text/html", "single-html", "path="+encodeURIComponent(name)
	case ".zip":
		contentType, sourceKind, query = "application/zip", "zip", "name="+encodeURIComponent(name)
	default:
		return "", nil, failCommand("artifact-unsupported", "対応していない artifact 種別です (.html/.htm/.zip のみ): %s", repo.artifact)
	}
	localDir := repo.baseDir
	if bundle, present := options["bundle-root"]; present {
		dir, err := validateBundleRoot(bundle, repo)
		if err != nil {
			return "", nil, err
		}
		localDir, sourceKind = dir, "directory"
	}
	credential, err := resolveCredential(endpoint, options, false)
	if err != nil {
		return "", nil, err
	}
	recordPath := publicarFile("projects.json")
	if err := probeProjectRecord(recordPath); err != nil {
		return "", nil, failCommand("project-record-unwritable", "~/.publicar/projects.json へ書き込めません。sandbox 実行では ~/.publicar への書込権限を確保してから helper を起動してください (HTTP 要求は送信していません)")
	}

	projectID := options["project-id"]
	id, _ := json.Marshal(projectID)
	project := projectIdentity{ID: id}
	var createdURL json.RawMessage
	if create {
		title, present := options["title"]
		if !present {
			title = strings.TrimSuffix(name, ext)
		}
		body, _ := json.Marshal(struct {
			Title string `json:"title"`
		}{title})
		created, err := apiRequest(endpoint, credential.apiKey, "/api/v1/projects", "application/json", body)
		if err != nil {
			return "", nil, err
		}
		response := decodeObject(created)
		identity := decodeObject(response["project"])
		if !jsonTruthy(identity["id"]) || !jsonTruthy(identity["alias"]) {
			return "", nil, failCommand("http-error", "project 作成レスポンスが不正です")
		}
		projectID = jsonString(identity["id"])
		project = projectIdentity{ID: identity["id"], Alias: identity["alias"]}
		createdURL = response["url"]
	}

	content, err := os.ReadFile(repo.artifact)
	if err != nil {
		return "", nil, err
	}
	path := "/api/v1/projects/" + encodeURIComponent(projectID) + "/deploy?" + query
	deployed, err := apiRequest(endpoint, credential.apiKey, path, contentType, content)
	if err != nil {
		return "", nil, err
	}
	url := decodeObject(deployed)["url"]
	if jsonNull(url) {
		url = createdURL
	}
	site := &deployedSite{project, url, localDir, sourceKind}
	if err := recordProject(recordPath, credential.alias, projectID, site); err != nil {
		return "", nil, &commandError{
			Code:    "project-record-failed",
			Message: "project は endpoint 上で作成/デプロイ済みだが、~/.publicar/projects.json への派生記録に失敗した。同じ create を再実行せず、created の project を使って記録を手動同期すること",
			Created: &createdProject{project.ID, project.Alias, site.URL, endpoint},
		}
	}
	return credential.alias, site, nil
}

func probeProjectRecord(path string) error {
	if _, err := os.Stat(path); err == nil {
		file, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			return err
		}
		return file.Close()
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return err
	}
	probe := filepath.Join(dir, fmt.Sprintf(".projects.json.precheck-%d", os.Getpid()))
	file, err := os.OpenFile(probe, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return err
	}
	closeErr := file.Close()
	removeErr := os.Remove(probe)
	if closeErr != nil {
		return closeErr
	}
	return removeErr
}

func recordProject(path, profile, projectID string, site *deployedSite) error {
	projects := readJSONObject(path)
	records := decodeObject(projects[profile])
	record := decodeObject(records[projectID])
	record["localDir"], _ = json.Marshal(site.LocalDir)
	record["url"] = site.URL
	record["sourceKind"], _ = json.Marshal(site.SourceKind)
	record["lastSyncedAt"], _ = json.Marshal(time.Now().UTC().Format("2006-01-02T15:04:05.000Z"))
	if site.Project.Alias != nil {
		record["alias"] = site.Project.Alias
	}
	records[projectID], _ = json.Marshal(record)
	projects[profile], _ = json.Marshal(records)
	return writeJSONFile(path, projects)
}
