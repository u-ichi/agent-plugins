package main

import (
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

type ciArchiveFile struct {
	Path        string `json:"path"`
	SizeBytes   int    `json:"size_bytes"`
	ContentHash string `json:"content_hash"`
}

type ciArchiveEntry struct {
	meta    ciArchiveFile
	content []byte
}

const ciMaxTotalBytes = 20 * 1024 * 1024

func readCIArchive(archive io.ReaderAt, size int64, merge bool) ([]ciArchiveEntry, map[string]bool, []byte, error) {
	const (
		maxFiles       = 200
		maxFileBytes   = 5 * 1024 * 1024
		maxManifest    = 128 * 1024
		zipMethodBzip2 = 12
	)
	bundle, err := zip.NewReader(archive, size)
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return nil, nil, nil, errCIUploadInput
	}
	bundle.RegisterDecompressor(zipMethodBzip2, func(compressed io.Reader) io.ReadCloser {
		return io.NopCloser(bzip2.NewReader(compressed))
	})

	var entries []ciArchiveEntry
	var files []ciArchiveFile
	paths := make(map[string]bool)
	var total uint64
	hasHTML := false
	for _, file := range bundle.File {
		if strings.HasSuffix(file.Name, "/") {
			continue
		}
		path := ciArchivePath(file)
		if !validCIArchivePath(path) || paths[path] {
			return nil, nil, nil, errors.New("ZIPに不正なファイルパスがあります")
		}
		if len(entries) == maxFiles || file.UncompressedSize64 > maxFileBytes ||
			file.UncompressedSize64 > ciMaxTotalBytes-total {
			return nil, nil, nil, errors.New("publicarのファイル数または容量上限を超えています")
		}
		source, err := file.Open()
		if err != nil {
			return nil, nil, nil, errCIUploadInput
		}
		content, err := io.ReadAll(io.LimitReader(source, maxFileBytes+1))
		source.Close()
		sizeMatches := uint64(len(content)) == file.UncompressedSize64
		if errors.Is(err, zip.ErrFormat) || !sizeMatches && (err == nil || errors.Is(err, io.ErrUnexpectedEOF)) {
			return nil, nil, nil, errors.New("ZIPのファイルサイズが一致しません")
		}
		if err != nil {
			return nil, nil, nil, errCIUploadInput
		}
		total += file.UncompressedSize64
		paths[path] = true
		hasHTML = hasHTML || strings.HasSuffix(path, ".html")
		hash := sha256.Sum256(content)
		meta := ciArchiveFile{path, len(content), base64.RawURLEncoding.EncodeToString(hash[:])}
		files = append(files, meta)
		entries = append(entries, ciArchiveEntry{meta, content})
	}
	if !merge && !hasHTML {
		return nil, nil, nil, errors.New("HTMLの入口ファイルが必要です")
	}

	var output bytes.Buffer
	encoder := json.NewEncoder(&output)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(struct {
		Files []ciArchiveFile `json:"files"`
	}{files}); err != nil {
		return nil, nil, nil, errCIUploadInput
	}
	manifest := bytes.TrimSuffix(output.Bytes(), []byte("\n"))
	// Go escapes these even with EscapeHTML off. ZIP paths cannot contain a literal backslash.
	manifest = bytes.ReplaceAll(manifest, []byte(`\u2028`), []byte("\u2028"))
	manifest = bytes.ReplaceAll(manifest, []byte(`\u2029`), []byte("\u2029"))
	if len(manifest) > maxManifest {
		return nil, nil, nil, errors.New("送信ファイル一覧が128KiBを超えています")
	}
	return entries, paths, manifest, nil
}

func ciArchivePath(file *zip.File) string {
	const utf8Flag = 1 << 11
	if file.Flags&utf8Flag != 0 {
		return file.Name
	}
	// ZIP names without the UTF-8 flag use CP437, including byte sequences that happen to be valid UTF-8.
	cp437 := []rune("ÇüéâäàåçêëèïîìÄÅÉæÆôöòûùÿÖÜ¢£¥₧ƒáíóúñÑªº¿⌐¬½¼¡«»░▒▓│┤╡╢╖╕╣║╗╝╜╛┐└┴┬├─┼╞╟╚╔╩╦╠═╬╧╨╤╥╙╘╒╓╫╪┘┌█▄▌▐▀αßΓπΣσµτΦΘΩδ∞φε∩≡±≥≤⌠⌡÷≈°∙·√ⁿ²■ ")
	var path strings.Builder
	for i := 0; i < len(file.Name); i++ {
		b := file.Name[i]
		if b < utf8.RuneSelf {
			path.WriteByte(b)
		} else {
			path.WriteRune(cp437[int(b)-utf8.RuneSelf])
		}
	}
	return path.String()
}

func validCIArchivePath(path string) bool {
	if path != strings.TrimSpace(path) || len(path) > 512 || !utf8.ValidString(path) ||
		strings.ContainsRune(path, '\\') {
		return false
	}
	for part := range strings.SplitSeq(path, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	for _, char := range path {
		if char < 32 || char == 127 {
			return false
		}
	}
	return true
}
