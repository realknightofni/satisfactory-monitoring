package main

import (
    "context"
    "fmt"
    "io"
    "log"
    "net/http"
    "strings"
    "time"
)

// startPoller runs a background goroutine that periodically fetches selected FRM endpoints.
// Returns a cancel function to stop the poller.
func startPoller(cfg Config, db DBLike, sessMgr *SessionManager) context.CancelFunc {
    ctx, cancel := context.WithCancel(context.Background())
    go func() {
        client := &http.Client{Timeout: 10 * time.Second}
        ticker := time.NewTicker(cfg.PollInterval)
        defer ticker.Stop()

        runOnce := func() {
            for _, ep := range cfg.PollEndpoints {
                u := fmt.Sprintf("%s/%s", strings.TrimRight(cfg.UpstreamBase, "/"), strings.TrimLeft(ep, "/"))
                req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
                if err != nil { continue }
                t0 := time.Now()
                resp, err := client.Do(req)
                if err != nil {
                    log.Printf("poller error for %s: %v", ep, err)
                    continue
                }
                body, _ := io.ReadAll(resp.Body)
                _ = resp.Body.Close()

                key := ep
                session := sessMgr.Get()
                baseURL := fmt.Sprintf("%s://%s", req.URL.Scheme, req.URL.Host)
                status := resp.StatusCode
                dur := time.Since(t0)
                processAndPersist(cfg, db, session, baseURL, key, status, body, dur)
            }
        }

        // initial immediate run
        runOnce()

        for {
            select {
            case <-ctx.Done():
                return
            case <-ticker.C:
                runOnce()
            }
        }
    }()
    return cancel
}
