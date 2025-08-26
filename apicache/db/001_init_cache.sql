-- Schema for API response cache

-- Latest snapshot per endpoint
CREATE TABLE IF NOT EXISTS cache_snapshot (
    id BIGSERIAL PRIMARY KEY,
    endpoint TEXT NOT NULL,
    url TEXT NOT NULL,
    session_name TEXT NOT NULL DEFAULT 'default',
    data TEXT NOT NULL,
    fetched_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS cache_snapshot_session ON cache_snapshot(session_name);
CREATE INDEX IF NOT EXISTS cache_snapshot_endpoint_url_session ON cache_snapshot(endpoint, url, session_name);

-- Full history (append-only)
CREATE TABLE IF NOT EXISTS cache_history (
    id BIGSERIAL PRIMARY KEY,
    endpoint TEXT NOT NULL,
    url TEXT NOT NULL,
    session_name TEXT NOT NULL DEFAULT 'default',
    data TEXT NOT NULL,
    fetched_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS cache_history_endpoint_time ON cache_history(endpoint, fetched_at DESC);
