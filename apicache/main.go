package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/tern/v2/migrate"
	_ "github.com/lib/pq"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

func lookupEnvWithDefault(k, d string) string {
	if v, ok := os.LookupEnv(k); ok {
		return v
	}
	return d
}

// config

type Config struct {
	ListenAddr       string
	CacheListenAddr  string
	FrmHost          string
	FrmPort          string
	UpstreamBase     string
	PgHost           string
	PgPort           string
	PgUser           string
	PgPassword       string
	PgDB             string
	MigrationDir     string
	MigrationTable   string
	DefaultSession   string
	SessionRefresh   time.Duration
	HistoryEndpoints []string
	HistoryRetention time.Duration
	PollInterval     time.Duration
	PollEndpoints    []string
	MemTTL           time.Duration
}

func loadConfig() Config {
	// Upstream FRM is defined by FRM_HOST/FRM_PORT
	// FRM_HOST is required and has no default
	frmHost, ok := os.LookupEnv("FRM_HOST")
	if !ok || strings.TrimSpace(frmHost) == "" {
		log.Fatal("FRM_HOST is required (no default); set environment variable FRM_HOST to the FRM host or IP")
	}
	frmPort := lookupEnvWithDefault("FRM_PORT", "8080")
	upstream := fmt.Sprintf("http://%s:%s", frmHost, frmPort)
	// parse session refresh interval
	sessRefreshStr := lookupEnvWithDefault("APICACHE_SESSION_REFRESH", "5s")
	sessRefresh, err := time.ParseDuration(sessRefreshStr)
	if err != nil || sessRefresh <= 0 {
		sessRefresh = 60 * time.Second
	}
	// Built-in allowlist of endpoints that should keep history
	histList := []string{
		"getFactory",
		"getExtractor",
		"getDrone",
		"getTrains",
		"getVehicles",
		"getTrainStation",
		"getTruckStation",
	}
	// Parse history retention duration (e.g., "1h", "30m"). Defaults to 1h.
	retStr := lookupEnvWithDefault("APICACHE_HISTORY_RETENTION", "1h")
	retDur, err := time.ParseDuration(retStr)
	if err != nil || retDur <= 0 {
		retDur = time.Hour
	}
	// Poll interval for built-in endpoint poller (supports time.ParseDuration; falls back to seconds if numeric)
	pollStr := lookupEnvWithDefault("FRM_POLL_INTERVAL", "30s")
	pollDur, err := time.ParseDuration(pollStr)
	if err != nil || pollDur <= 0 {
		// allow plain integers to mean seconds
		if sec, err2 := strconv.Atoi(pollStr); err2 == nil && sec > 0 {
			pollDur = time.Duration(sec) * time.Second
		} else {
			pollDur = 30 * time.Second
		}
	}
	// Reverted to original minimal poll list
	pollEndpoints := []string{
		"getCrateInv",
		"getGenerators",
	}
	// In-memory cache TTL
	memTTLStr := lookupEnvWithDefault("APICACHE_MEM_TTL", "5s")
	memTTL, err := time.ParseDuration(memTTLStr)
	if err != nil || memTTL <= 0 {
		memTTL = 5 * time.Second
	}
	return Config{
		ListenAddr:       lookupEnvWithDefault("APICACHE_LISTEN", ":8080"),
		CacheListenAddr:  lookupEnvWithDefault("APICACHE_CACHE_LISTEN", ":8081"),
		FrmHost:          frmHost,
		FrmPort:          frmPort,
		UpstreamBase:     upstream,
		PgHost:           lookupEnvWithDefault("PG_HOST", "postgres"),
		PgPort:           lookupEnvWithDefault("PG_PORT", "5432"),
		PgUser:           lookupEnvWithDefault("PG_USER", "postgres"),
		PgPassword:       lookupEnvWithDefault("PG_PASSWORD", "secretpassword"),
		PgDB:             lookupEnvWithDefault("PG_DB", "postgres"),
		MigrationDir:     lookupEnvWithDefault("MIGRATION_DIR", "/var/lib/apicache"),
		MigrationTable:   lookupEnvWithDefault("MIGRATION_TABLE", "apicache_schema_version"),
		DefaultSession:   lookupEnvWithDefault("APICACHE_SESSION", "default"),
		SessionRefresh:   sessRefresh,
		HistoryEndpoints: histList,
		HistoryRetention: retDur,
		PollInterval:     pollDur,
		PollEndpoints:    pollEndpoints,
		MemTTL:           memTTL,
	}
}

// shouldKeepHistory returns true when the given endpoint is whitelisted via the
// built-in allowlist. There is no runtime toggle.
func (c Config) shouldKeepHistory(endpoint string) bool {
	if len(c.HistoryEndpoints) == 0 {
		return false
	}
	for _, ep := range c.HistoryEndpoints {
		if ep == endpoint {
			return true
		}
	}
	return false
}

// session name handling
type SessionInfo struct {
	SessionName string `json:"SessionName"`
}

type SessionManager struct {
	mu      sync.RWMutex
	current string
	lastOK  time.Time
	// optional persistence and cache wiring
	persistCfg *Config
	persistDB  DBLike
}

func NewSessionManager(initial string) *SessionManager {
	return &SessionManager{current: initial}
}

func (s *SessionManager) Get() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current
}

func (s *SessionManager) Set(v string) {
	s.mu.Lock()
	s.current = v
	s.mu.Unlock()
}

func (s *SessionManager) LastOK() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastOK
}

// EnablePersistence allows SessionManager to store getSessionInfo responses
// into Postgres and the in-memory cache for the cache port.
func (s *SessionManager) EnablePersistence(cfg Config, db DBLike) {
	s.mu.Lock()
	s.persistCfg = &cfg
	s.persistDB = db
	s.mu.Unlock()
}

func (s *SessionManager) Start(ctx context.Context, upstreamBase string, interval time.Duration) {
	// immediate attempt
	s.refresh(upstreamBase)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.refresh(upstreamBase)
		}
	}
}

func (s *SessionManager) refresh(upstreamBase string) {
	url := fmt.Sprintf("%s/getSessionInfo", strings.TrimRight(upstreamBase, "/"))
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return
	}
	// simple short client
	client := &http.Client{Timeout: 5 * time.Second}
	t0 := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("session refresh error: %v", err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Printf("session refresh non-200: %d", resp.StatusCode)
		return
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	var si SessionInfo
	if err := json.Unmarshal(bodyBytes, &si); err != nil {
		log.Printf("session decode error: %v", err)
		return
	}
	if name := si.SessionName; name != "" {
		prev := s.Get()
		if name != prev {
			log.Printf("session changed: %q -> %q", prev, name)
		}
		s.mu.Lock()
		s.current = name
		s.lastOK = time.Now()
		s.mu.Unlock()

		// Optionally persist and cache the getSessionInfo response so 8081 can serve it
		s.mu.RLock()
		cfgPtr := s.persistCfg
		db := s.persistDB
		s.mu.RUnlock()
		if cfgPtr != nil && db != nil {
			key := "getSessionInfo"
			baseURL := fmt.Sprintf("%s://%s", req.URL.Scheme, req.URL.Host)
			status := resp.StatusCode
			dur := time.Since(t0)
			// Persist snapshot (not on history allowlist)
			processAndPersist(*cfgPtr, db, name, baseURL, key, status, bodyBytes, dur)
			// Populate in-memory cache for cache port consumers
			if globalMemCache != nil {
				globalMemCache.Set(key, status, "application/json", bodyBytes)
			}
		}
	}
}

func mustOpenDB(cfg Config) *sql.DB {
	psql := fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=disable", cfg.PgHost, cfg.PgPort, cfg.PgUser, cfg.PgPassword, cfg.PgDB)
	db, err := sql.Open("postgres", psql)
	if err != nil {
		log.Fatalf("db open: %v", err)
	}
	for i := 0; i < 10; i++ {
		if err := db.Ping(); err == nil {
			return db
		}
		log.Println("waiting for postgres...")
		time.Sleep(2 * time.Second)
	}
	log.Fatal("db not reachable")
	return nil
}

func buildCacheKey(u *url.URL) string {
	// Only use the path component without leading '/'; ignore query entirely.
	p := strings.TrimPrefix(u.Path, "/")
	return p
}

// context key for timing
type ctxKey string

const ctxStart ctxKey = "apicache_start"

// metrics are defined in metrics.go

// global in-memory cache for the cache server
var globalMemCache *MemoryCache

func newReverseProxy(cfg Config, db *sql.DB, getSession func() string) *httputil.ReverseProxy {
	target, err := url.Parse(cfg.UpstreamBase)
	if err != nil {
		log.Fatalf("invalid FRM upstream: %v", err)
	}
	rp := httputil.NewSingleHostReverseProxy(target)

	// Ensure Host header matches upstream
	originalDirector := rp.Director
	rp.Director = func(req *http.Request) {
		originalDirector(req)
		// Preserve path and query as client sent
		req.Host = target.Host
		// record start time in context for duration measurement
		*req = *req.WithContext(context.WithValue(req.Context(), ctxStart, time.Now()))
	}

	// Capture response and persist asynchronously
	rp.ModifyResponse = func(res *http.Response) error {
		// Measure duration
		start, _ := res.Request.Context().Value(ctxStart).(time.Time)
		if start.IsZero() {
			start = time.Now()
		}
		dur := time.Since(start)

		// Read and restore body
		var bodyBytes []byte
		if res.Body != nil {
			b, err := io.ReadAll(res.Body)
			if err != nil {
				return nil // don't break proxy on cache failure
			}
			bodyBytes = b
			res.Body.Close()
			res.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			// Fix Content-Length if present
			res.Header.Del("Content-Length")
		}

		// Build cache key and base URL
		key := buildCacheKey(res.Request.URL)
		session := getSession()
		baseURL := fmt.Sprintf("%s://%s", res.Request.URL.Scheme, res.Request.URL.Host)
		status := res.StatusCode

		// Delegate common processing (metrics + persistence)
		processAndPersist(cfg, db, session, baseURL, key, status, bodyBytes, dur)
		// Also populate in-memory cache for the key with content-type
		ct := res.Header.Get("Content-Type")
		if ct == "" {
			ct = "application/json"
		}
		if globalMemCache != nil {
			globalMemCache.Set(key, status, ct, bodyBytes)
		}
		return nil
	}

	// Don't expose our own error text to clients unnecessarily
	rp.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		http.Error(w, "Bad Gateway", http.StatusBadGateway)
	}

	return rp
}

func main() {
	cfg := loadConfig()
	db := mustOpenDB(cfg)
	defer db.Close()

	// init in-memory cache
	globalMemCache = NewMemoryCache(cfg.MemTTL)

	// Register metrics (ignore AlreadyRegistered errors)
	RegisterMetrics()

	// Run migrations (tern) using pgx
	migrateConn, err := pgx.Connect(context.Background(), fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=disable", cfg.PgHost, cfg.PgPort, cfg.PgUser, cfg.PgPassword, cfg.PgDB))
	if err != nil {
		log.Printf("migrate connect error: %v", err)
	} else {
		m, err := migrate.NewMigrator(context.Background(), migrateConn, cfg.MigrationTable)
		if err != nil {
			log.Printf("migrator create error: %v", err)
		} else {
			m.LoadMigrations(os.DirFS(cfg.MigrationDir))
			m.OnStart = func(_ int32, name, direction, _ string) {
				log.Printf("Migrating %s: %s", direction, name)
			}
			if err = m.Migrate(context.Background()); err != nil {
				log.Printf("migration error: %v", err)
			}
		}
	}

	mux := http.NewServeMux()
	// Expose Prometheus metrics
	mux.Handle("/metrics", promhttp.Handler())
	// Build one proxy and reuse it
	// session manager
	sessMgr := NewSessionManager(cfg.DefaultSession)
	// Enable optional persistence and cache wiring for getSessionInfo
	sessMgr.EnablePersistence(cfg, db)
	sessCtx, sessCancel := context.WithCancel(context.Background())
	defer sessCancel()
	go sessMgr.Start(sessCtx, cfg.UpstreamBase, cfg.SessionRefresh)

	// Session status endpoint for homepage live timer (after sessMgr is initialized)
	mux.HandleFunc("/status/session", func(w http.ResponseWriter, r *http.Request) {
		type sessStatus struct {
			LastOKUnix  int64  `json:"last_ok_unix"`
			LastOKISO   string `json:"last_ok_iso"`
			NowUnix     int64  `json:"now_unix"`
			SessionName string `json:"session_name"`
		}
		last := sessMgr.LastOK()
		st := sessStatus{
			LastOKUnix:  0,
			LastOKISO:   "",
			NowUnix:     time.Now().Unix(),
			SessionName: sessMgr.Get(),
		}
		if !last.IsZero() {
			st.LastOKUnix = last.Unix()
			st.LastOKISO = last.Format(time.RFC3339)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(st)
	})

	proxy := newReverseProxy(cfg, db, sessMgr.Get)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		// Serve a simple homepage at root; proxy everything else
		if r.URL.Path == "/" || r.URL.Path == "" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = io.WriteString(w, renderHomePage(cfg, sessMgr.Get()))
			return
		}
		proxy.ServeHTTP(w, r)
	})

	// Memory cache server: serves cached results with TTL and falls back to upstream
	cacheMux := http.NewServeMux()
	// Session status endpoint for cache homepage heartbeat
	cacheMux.HandleFunc("/status/session", func(w http.ResponseWriter, r *http.Request) {
		type sessStatus struct {
			LastOKUnix  int64  `json:"last_ok_unix"`
			LastOKISO   string `json:"last_ok_iso"`
			NowUnix     int64  `json:"now_unix"`
			SessionName string `json:"session_name"`
		}
		last := sessMgr.LastOK()
		st := sessStatus{
			LastOKUnix:  0,
			LastOKISO:   "",
			NowUnix:     time.Now().Unix(),
			SessionName: sessMgr.Get(),
		}
		if !last.IsZero() {
			st.LastOKUnix = last.Unix()
			st.LastOKISO = last.Format(time.RFC3339)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(st)
	})
	cacheMux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		// Serve same homepage on cache port
		if r.URL.Path == "/" || r.URL.Path == "" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = io.WriteString(w, renderHomePage(cfg, sessMgr.Get()))
			return
		}
		key := strings.TrimPrefix(r.URL.Path, "/")
		if status, ct, body, ok := globalMemCache.Get(key); ok {
			cacheRequestCtr.WithLabelValues("hit").Inc()
			if ct != "" {
				w.Header().Set("Content-Type", ct)
			}
			w.WriteHeader(status)
			_, _ = w.Write(body)
			return
		}
		cacheRequestCtr.WithLabelValues("miss").Inc()
		// Fallback: proxy the request; ModifyResponse will populate cache
		proxy.ServeHTTP(w, r)
	})

	// Start a background poller for selected endpoints
	if len(cfg.PollEndpoints) > 0 && cfg.PollInterval > 0 {
		pollCancel := startPoller(cfg, db, sessMgr)
		defer pollCancel()
	}

	srv := &http.Server{Addr: cfg.ListenAddr, Handler: mux}
	cacheSrv := &http.Server{Addr: cfg.CacheListenAddr, Handler: cacheMux}
	go func() {
		log.Printf("apicache listening on %s", cfg.ListenAddr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("listen: %v", err)
		}
	}()
	go func() {
		log.Printf("apicache cache listening on %s (TTL %s)", cfg.CacheListenAddr, cfg.MemTTL)
		if err := cacheSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("cache listen: %v", err)
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	_ = cacheSrv.Shutdown(ctx)
}
