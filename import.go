package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var columns = []string{"id", "name", "category", "price", "create_date"}
var decimalPrice = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

type importStats struct {
	TotalCount      int         `json:"total_count"`
	DuplicatesCount int         `json:"duplicates_count"`
	TotalItems      int         `json:"total_items"`
	TotalCategories int         `json:"total_categories"`
	TotalPrice      json.Number `json:"total_price"`
}

func validDate(s string) bool {
	date, err := time.Parse(time.DateOnly, s)
	return err == nil && date.Year() > 0
}

func csvColumns(reader *csv.Reader) (map[string]int, error) {
	header, err := reader.Read()
	if err != nil || len(header) != len(columns) {
		return nil, errors.New("expected CSV header: id,name,category,price,create_date")
	}
	index := make(map[string]int, len(header))
	for i, field := range header {
		index[strings.TrimSpace(strings.TrimPrefix(field, "\uFEFF"))] = i
	}
	for _, name := range columns {
		if _, ok := index[name]; !ok {
			return nil, errors.New("missing CSV column: " + name)
		}
	}
	return index, nil
}

func (s server) importPrices(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("type")
	if !r.URL.Query().Has("type") {
		kind = "zip"
	}
	data, err := readUpload(w, r)
	if err == nil {
		data, err = archivedCSV(data, kind)
	}
	if err != nil {
		status := http.StatusBadRequest
		var sizeError *http.MaxBytesError
		if errors.Is(err, errTooLarge) || errors.As(err, &sizeError) {
			status = http.StatusRequestEntityTooLarge
		}
		http.Error(w, err.Error(), status)
		return
	}
	reader := csv.NewReader(bytes.NewReader(data))
	index, err := csvColumns(reader)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	stats, err := s.saveRows(r.Context(), reader, index)
	if err != nil {
		internalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(stats)
}

func (s server) saveRows(ctx context.Context, reader *csv.Reader, index map[string]int) (importStats, error) {
	var stats importStats
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return stats, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "LOCK TABLE prices IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return stats, err
	}
	insert, err := tx.PrepareContext(ctx, `INSERT INTO prices (id, name, category, price, create_date)
		VALUES ($1, $2, $3, $4, $5) ON CONFLICT (name, category, price, create_date) DO NOTHING`)
	if err != nil {
		return stats, err
	}
	defer insert.Close()
	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		stats.TotalCount++
		if err != nil {
			continue
		}
		for i := range row {
			row[i] = strings.TrimSpace(row[i])
		}
		id, err := strconv.ParseInt(row[index["id"]], 10, 64)
		name, category := row[index["name"]], row[index["category"]]
		price, date := row[index["price"]], row[index["create_date"]]
		if err != nil || id <= 0 || !validText(name) || !validText(category) ||
			!decimalPrice.MatchString(price) || !validDate(date) {
			continue
		}
		result, err := insert.ExecContext(ctx, id, name, category, price, date)
		if err != nil {
			return stats, err
		}
		added, err := result.RowsAffected()
		if err != nil {
			return stats, err
		}
		stats.TotalItems += int(added)
		if added == 0 {
			stats.DuplicatesCount++
		}
	}
	var sum string
	err = tx.QueryRowContext(ctx, `SELECT COUNT(DISTINCT category), COALESCE(SUM(price), 0)::text FROM prices`).
		Scan(&stats.TotalCategories, &sum)
	if err != nil {
		return stats, err
	}
	stats.TotalPrice = json.Number(sum)
	return stats, tx.Commit()
}

func validText(value string) bool {
	return value != "" && utf8.ValidString(value) && !strings.ContainsRune(value, 0)
}
