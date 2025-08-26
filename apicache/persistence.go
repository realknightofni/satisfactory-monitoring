package main

import (
    "database/sql"
    "encoding/json"
    "fmt"
    "log"
    "strings"
    "time"
)

// DBLike abstracts the subset of *sql.DB used by persistence to improve testability.
type DBLike interface {
    Begin() (*sql.Tx, error)
}

// processAndPersist centralizes metrics recording and DB persistence for a fetched endpoint response
func processAndPersist(cfg Config, db DBLike, session, baseURL, key string, status int, bodyBytes []byte, dur time.Duration) {
    // Record Prometheus metrics (low-cardinality labels)
    pathLabel := key // already trimmed leading slash via buildCacheKey
    statusLabel := fmt.Sprintf("%d", status)
    frmHostLabel := cfg.FrmHost
    durationHist.WithLabelValues(frmHostLabel, pathLabel, statusLabel).Observe(dur.Seconds())
    payloadHist.WithLabelValues(frmHostLabel, pathLabel, statusLabel).Observe(float64(len(bodyBytes)))
    requestsCtr.WithLabelValues(frmHostLabel, pathLabel, statusLabel).Inc()

    // Do not cache favicon.ico requests
    if strings.EqualFold(key, "favicon.ico") || strings.HasSuffix(strings.ToLower(key), "favicon.ico") {
        return
    }

    go func() {
        // Split JSON arrays into individual elements; fallback to single element
        elements := []json.RawMessage{}
        if len(bodyBytes) > 0 {
            if err := json.Unmarshal(bodyBytes, &elements); err != nil {
                // not an array; treat as single element
                elements = []json.RawMessage{json.RawMessage(bodyBytes)}
            }
        }
        tx, err := db.Begin()
        if err != nil {
            log.Printf("snapshot tx begin: %v", err)
            return
        }
        defer func() {
            if err != nil {
                _ = tx.Rollback()
            } else {
                _ = tx.Commit()
            }
        }()
        // Clear existing snapshot rows for this endpoint/url/session
        if _, err = tx.Exec(`DELETE FROM cache_snapshot WHERE endpoint=$1 AND url=$2 AND session_name=$3`, key, baseURL, session); err != nil {
            log.Printf("snapshot delete: %v", err)
            return
        }
        // Insert each element
        for _, el := range elements {
            if _, err = tx.Exec(`
                INSERT INTO cache_snapshot(endpoint, url, session_name, data, fetched_at)
                VALUES($1,$2,$3,$4, now())
            `, key, baseURL, session, string(el)); err != nil {
                log.Printf("snapshot insert: %v", err)
                return
            }
            if cfg.shouldKeepHistory(key) {
                if _, err = tx.Exec(`
                    INSERT INTO cache_history(endpoint, url, session_name, data, fetched_at)
                    VALUES($1,$2,$3,$4, now())
                `, key, baseURL, session, string(el)); err != nil {
                    log.Printf("history insert: %v", err)
                    return
                }
            }
        }
        // Apply retention for history rows (delete older than configured retention)
        if cfg.shouldKeepHistory(key) {
            cutoff := time.Now().Add(-cfg.HistoryRetention)
            if _, err = tx.Exec(`
                DELETE FROM cache_history
                WHERE endpoint=$1 AND url=$2 AND session_name=$3 AND fetched_at < $4
            `, key, baseURL, session, cutoff); err != nil {
                log.Printf("history retention delete: %v", err)
                return
            }
        }
    }()
}
