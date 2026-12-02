package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"time"

	_ "github.com/lib/pq"
)

type server struct {
	db *sql.DB
}

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func run() error {
	address := url.URL{
		Scheme:   "postgres",
		Host:     net.JoinHostPort(env("POSTGRES_HOST", "localhost"), env("POSTGRES_PORT", "5432")),
		User:     url.UserPassword(env("POSTGRES_USER", "validator"), env("POSTGRES_PASSWORD", "val1dat0r")),
		Path:     env("POSTGRES_DB", "project-sem-1"),
		RawQuery: "sslmode=disable&connect_timeout=5",
	}
	db, err := sql.Open("postgres", address.String())
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(8)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS prices (
		id BIGINT NOT NULL,
		name TEXT NOT NULL,
		category TEXT NOT NULL,
		price NUMERIC NOT NULL CHECK (price >= 0),
		create_date DATE NOT NULL,
		UNIQUE (name, category, price, create_date)
	)`)
	if err != nil {
		return err
	}
	app := server{db: db}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v0/prices", app.importPrices)
	mux.HandleFunc("GET /api/v0/prices", app.exportPrices)
	srv := http.Server{
		Addr: ":8080", Handler: mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       2 * time.Minute,
		IdleTimeout:       time.Minute,
	}
	log.Print("Listening on :8080")
	return srv.ListenAndServe()
}

func main() {
	if err := run(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

func internalError(w http.ResponseWriter, err error) {
	log.Print(err)
	http.Error(w, "Internal server error", http.StatusInternalServerError)
}
