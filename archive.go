package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"
)

const maxArchiveSize = 16 << 20
const maxCSVSize = 32 << 20

var errTooLarge = errors.New("archive or CSV exceeds the size limit")

func readUpload(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxArchiveSize+(1<<20))
	var src io.Reader = r.Body
	if r.Header.Get("Content-Type") != "" {
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil {
			return nil, errors.New("invalid Content-Type")
		}
		if mediaType == "multipart/form-data" {
			parts, err := r.MultipartReader()
			if err != nil {
				return nil, err
			}
			for {
				part, err := parts.NextPart()
				if errors.Is(err, io.EOF) {
					return nil, errors.New("missing multipart field file")
				}
				if err != nil {
					return nil, err
				}
				if part.FormName() == "file" && part.FileName() != "" {
					src = part
					break
				}
			}
		}
	}
	return readLimited(src, maxArchiveSize)
}

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if int64(len(data)) > limit {
		return nil, errTooLarge
	}
	return data, err
}

func isCSV(name string) bool {
	base := path.Base(name)
	return !strings.HasPrefix(base, ".") && strings.EqualFold(path.Ext(base), ".csv")
}

func archivedCSV(data []byte, kind string) ([]byte, error) {
	var contents []byte
	readCSV := func(r io.Reader) error {
		if contents != nil {
			return errors.New("expected one CSV file in the archive")
		}
		var err error
		contents, err = readLimited(r, maxCSVSize)
		return err
	}
	switch kind {
	case "zip":
		reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, err
		}
		for _, file := range reader.File {
			if !file.Mode().IsRegular() || !isCSV(file.Name) {
				continue
			}
			r, err := file.Open()
			if err != nil {
				return nil, err
			}
			err = readCSV(r)
			r.Close()
			if err != nil {
				return nil, err
			}
		}
	case "tar":
		reader := tar.NewReader(bytes.NewReader(data))
		for {
			file, err := reader.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, err
			}
			if file.Typeflag == tar.TypeReg && isCSV(file.Name) {
				if err := readCSV(reader); err != nil {
					return nil, err
				}
			}
		}
	default:
		return nil, errors.New("type must be zip or tar")
	}
	if contents == nil {
		return nil, errors.New("no CSV file in the archive")
	}
	return contents, nil
}
