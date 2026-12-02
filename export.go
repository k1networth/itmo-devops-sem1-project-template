package main

import (
	"archive/zip"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
)

type filters struct {
	start, end string
	min, max   *int64
}

func parseFilters(query url.Values) (filters, error) {
	var f filters
	for _, key := range []string{"start", "end", "min", "max"} {
		values, ok := query[key]
		if !ok {
			continue
		}
		if len(values) != 1 {
			return f, errors.New("repeated filter: " + key)
		}
		value := values[0]
		switch key {
		case "start", "end":
			if !validDate(value) {
				return f, errors.New(key + " must have format YYYY-MM-DD")
			}
			if key == "start" {
				f.start = value
			} else {
				f.end = value
			}
		case "min", "max":
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil || n <= 0 {
				return f, errors.New(key + " must be a positive integer")
			}
			if key == "min" {
				f.min = &n
			} else {
				f.max = &n
			}
		}
	}
	if f.start != "" && f.end != "" && f.start > f.end {
		return f, errors.New("start exceeds end")
	}
	if f.min != nil && f.max != nil && *f.min > *f.max {
		return f, errors.New("min exceeds max")
	}
	return f, nil
}

func (s server) exportPrices(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		http.Error(w, "invalid query string", http.StatusBadRequest)
		return
	}
	f, err := parseFilters(query)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	file, err := os.CreateTemp("", "prices-*.zip")
	if err != nil {
		internalError(w, err)
		return
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err = s.writeArchive(r.Context(), file, f); err == nil {
		_, err = file.Seek(0, io.SeekStart)
	}
	if err != nil {
		internalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="prices.zip"`)
	io.Copy(w, file)
}

func (s server) writeArchive(ctx context.Context, dst io.Writer, f filters) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, category, price::text, to_char(create_date, 'YYYY-MM-DD')
		FROM prices
		WHERE (NULLIF($1, '')::date IS NULL OR create_date >= NULLIF($1, '')::date)
		  AND (NULLIF($2, '')::date IS NULL OR create_date <= NULLIF($2, '')::date)
		  AND ($3::numeric IS NULL OR price >= $3)
		  AND ($4::numeric IS NULL OR price <= $4)
		ORDER BY create_date, id, name, category, prices.price`, f.start, f.end, f.min, f.max)
	if err != nil {
		return err
	}
	defer rows.Close()
	archive := zip.NewWriter(dst)
	entry, err := archive.Create("data.csv")
	if err != nil {
		return err
	}
	writer := csv.NewWriter(entry)
	if err := writer.Write(columns); err != nil {
		return err
	}
	for rows.Next() {
		var record [5]string
		if err := rows.Scan(&record[0], &record[1], &record[2], &record[3], &record[4]); err != nil {
			return err
		}
		if err := writer.Write(record[:]); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return err
	}
	return archive.Close()
}
