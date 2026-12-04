package store

// migrations holds ordered, idempotent-per-version schema migrations.
var migrations = [][]string{
	{ // v1 — matches docs/labexp-plan.md Section 6
		`CREATE TABLE repos (
			id            INTEGER PRIMARY KEY,
			slug          TEXT NOT NULL UNIQUE,
			git_url       TEXT NOT NULL DEFAULT '',
			local_path    TEXT NOT NULL DEFAULT '',
			default_ref   TEXT NOT NULL DEFAULT 'main',
			metadata_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(metadata_json)),
			created_at    TEXT NOT NULL,
			updated_at    TEXT NOT NULL
		)`,
		`CREATE TABLE experiments (
			id              INTEGER PRIMARY KEY,
			repo_id         INTEGER NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
			slug            TEXT NOT NULL,
			kind            TEXT NOT NULL CHECK (kind IN ('dst','property','fuzz','soak','release-it','race','bench','script')),
			backend         TEXT NOT NULL CHECK (backend IN ('local','k8s','k8s-scenario')),
			seed_mode       TEXT NOT NULL CHECK (seed_mode IN ('none','loop','range','duration')),
			spec_json       TEXT NOT NULL CHECK (json_valid(spec_json)),
			enabled         INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)),
			priority        INTEGER NOT NULL DEFAULT 50,
			exclusive       INTEGER NOT NULL DEFAULT 0 CHECK (exclusive IN (0,1)),
			seed_cursor     INTEGER NOT NULL DEFAULT 1 CHECK (seed_cursor >= 1),
			seed_target     INTEGER NOT NULL DEFAULT 0 CHECK (seed_target >= 0),
			created_at      TEXT NOT NULL,
			updated_at      TEXT NOT NULL,
			UNIQUE(repo_id, slug)
		)`,
		`CREATE TRIGGER experiments_seed_cursor_monotonic BEFORE UPDATE ON experiments
			WHEN NEW.seed_cursor < OLD.seed_cursor
			BEGIN SELECT RAISE(ABORT, 'seed_cursor must be monotonic'); END`,
		`CREATE TABLE campaigns (
			id             INTEGER PRIMARY KEY,
			slug           TEXT NOT NULL UNIQUE,
			experiment_id  INTEGER NOT NULL REFERENCES experiments(id) ON DELETE CASCADE,
			goal_type      TEXT NOT NULL CHECK (goal_type IN ('once','seed_range','seed_count','duration','continuous')),
			seed_start     INTEGER,
			seed_end       INTEGER,
			duration_sec   INTEGER,
			status         TEXT NOT NULL CHECK (status IN ('active','paused','completed','failed','canceled')),
			params_json    TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(params_json)),
			created_at     TEXT NOT NULL,
			updated_at     TEXT NOT NULL,
			completed_at   TEXT
		)`,
		`CREATE INDEX idx_campaigns_experiment_status ON campaigns(experiment_id, status)`,
		`CREATE TABLE queue_items (
			id               INTEGER PRIMARY KEY,
			campaign_id      INTEGER REFERENCES campaigns(id) ON DELETE SET NULL,
			experiment_id    INTEGER NOT NULL REFERENCES experiments(id) ON DELETE CASCADE,
			priority         INTEGER NOT NULL DEFAULT 50,
			seed_base        INTEGER,
			seed_count       INTEGER,
			duration_sec     INTEGER,
			params_json      TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(params_json)),
			est_cpu_millis   INTEGER NOT NULL,
			est_mem_mb       INTEGER NOT NULL,
			est_duration_sec INTEGER NOT NULL,
			status           TEXT NOT NULL CHECK (status IN ('queued','leased','running','done','canceled')),
			lease_holder     TEXT,
			lease_expires_at TEXT,
			not_before       TEXT,
			created_at       TEXT NOT NULL,
			updated_at       TEXT NOT NULL
		)`,
		`CREATE INDEX idx_queue_items_poll ON queue_items(status, priority DESC, created_at ASC)`,
		`CREATE INDEX idx_queue_items_campaign ON queue_items(campaign_id)`,
		`CREATE INDEX idx_queue_items_experiment ON queue_items(experiment_id, status)`,
		`CREATE TABLE runs (
			id                  INTEGER PRIMARY KEY,
			queue_item_id       INTEGER REFERENCES queue_items(id) ON DELETE SET NULL,
			campaign_id         INTEGER REFERENCES campaigns(id) ON DELETE SET NULL,
			experiment_id       INTEGER NOT NULL REFERENCES experiments(id) ON DELETE CASCADE,
			attempt             INTEGER NOT NULL DEFAULT 1,
			backend             TEXT NOT NULL,
			git_commit          TEXT NOT NULL DEFAULT '',
			image_digest        TEXT NOT NULL DEFAULT '',
			toolchain           TEXT NOT NULL DEFAULT '',
			argv_json           TEXT NOT NULL CHECK (json_valid(argv_json)),
			seed_base           INTEGER,
			seed_count          INTEGER,
			seeds_passed        INTEGER NOT NULL DEFAULT 0,
			seeds_failed        INTEGER NOT NULL DEFAULT 0,
			seeds_skipped       INTEGER NOT NULL DEFAULT 0,
			status              TEXT NOT NULL CHECK (status IN ('running','passed','failed','incomplete','canceled','infra_error')),
			exit_code           INTEGER,
			signal              TEXT,
			failure_fingerprint TEXT NOT NULL DEFAULT '',
			replay_cmd          TEXT NOT NULL DEFAULT '',
			artifact_dir        TEXT NOT NULL,
			started_at          TEXT NOT NULL,
			finished_at         TEXT,
			duration_ms         INTEGER
		)`,
		`CREATE INDEX idx_runs_experiment_started ON runs(experiment_id, started_at DESC)`,
		`CREATE INDEX idx_runs_status_started ON runs(status, started_at DESC)`,
		`CREATE INDEX idx_runs_campaign ON runs(campaign_id)`,
		`CREATE TABLE run_resources (
			run_id                 INTEGER PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
			wall_ms                INTEGER NOT NULL,
			cpu_user_ms            INTEGER NOT NULL DEFAULT 0,
			cpu_sys_ms             INTEGER NOT NULL DEFAULT 0,
			peak_rss_bytes         INTEGER NOT NULL DEFAULT 0,
			disk_written_bytes     INTEGER NOT NULL DEFAULT 0,
			oom_killed             INTEGER NOT NULL DEFAULT 0 CHECK (oom_killed IN (0,1)),
			host_load_1m_start     REAL NOT NULL DEFAULT 0,
			host_mem_avail_mb      INTEGER NOT NULL DEFAULT 0,
			k8s_pod_name           TEXT NOT NULL DEFAULT '',
			k8s_termination_reason TEXT NOT NULL DEFAULT '',
			recorded_at            TEXT NOT NULL
		)`,
		`CREATE TABLE resource_profiles (
			experiment_id          INTEGER PRIMARY KEY REFERENCES experiments(id) ON DELETE CASCADE,
			sample_count           INTEGER NOT NULL DEFAULT 0,
			p50_duration_ms        INTEGER NOT NULL DEFAULT 0,
			p90_duration_ms        INTEGER NOT NULL DEFAULT 0,
			ms_per_seed_p90        REAL NOT NULL DEFAULT 0,
			p95_peak_rss_bytes     INTEGER NOT NULL DEFAULT 0,
			p95_cpu_millis         INTEGER NOT NULL DEFAULT 0,
			oom_count              INTEGER NOT NULL DEFAULT 0,
			recommended_chunk_size INTEGER NOT NULL DEFAULT 1,
			updated_at             TEXT NOT NULL
		)`,
		`CREATE TABLE events (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			ts           TEXT NOT NULL,
			actor        TEXT NOT NULL,
			entity_type  TEXT NOT NULL,
			entity_id    INTEGER,
			event_type   TEXT NOT NULL,
			payload_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(payload_json))
		)`,
		`CREATE INDEX idx_events_entity ON events(entity_type, entity_id, id)`,
		`CREATE INDEX idx_events_type ON events(event_type, id)`,
		`CREATE TRIGGER events_no_update BEFORE UPDATE ON events
			BEGIN SELECT RAISE(ABORT, 'events are append-only'); END`,
		`CREATE TRIGGER events_no_delete BEFORE DELETE ON events
			BEGIN SELECT RAISE(ABORT, 'events are append-only'); END`,
	},
	{
		`CREATE TRIGGER events_no_replace BEFORE INSERT ON events
			WHEN EXISTS (SELECT 1 FROM events WHERE id = NEW.id)
			BEGIN SELECT RAISE(ABORT, 'events are append-only'); END`,
	},
	{
		`ALTER TABLE runs ADD COLUMN replay_inputs TEXT CHECK (replay_inputs IS NULL OR json_valid(replay_inputs))`,
	},
	{
		`CREATE TABLE foreground_leases (
			holder        TEXT PRIMARY KEY,
			experiment_id INTEGER NOT NULL REFERENCES experiments(id) ON DELETE CASCADE,
			cpu           INTEGER NOT NULL CHECK (cpu >= 0),
			mem           INTEGER NOT NULL CHECK (mem >= 0),
			exclusive     INTEGER NOT NULL CHECK (exclusive IN (0, 1)),
			expires_at    TEXT NOT NULL
		)`,
	},
	{
		`ALTER TABLE queue_items ADD COLUMN lease_exclusive INTEGER CHECK (lease_exclusive IN (0, 1))`,
		`ALTER TABLE foreground_leases ADD COLUMN queue_item_id INTEGER REFERENCES queue_items(id) ON DELETE CASCADE`,
	},
	{ // quarantine state, separate from experiments.enabled (plan §5.4, build item B5)
		`ALTER TABLE experiments ADD COLUMN quarantine_state TEXT NOT NULL DEFAULT 'none' CHECK (quarantine_state IN ('none','quarantined','probation'))`,
		`ALTER TABLE experiments ADD COLUMN quarantine_reason TEXT NOT NULL DEFAULT '' CHECK (quarantine_reason IN ('','fingerprint','infra','timeout','manual'))`,
		`ALTER TABLE experiments ADD COLUMN quarantine_fingerprint TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE experiments ADD COLUMN quarantine_note TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE experiments ADD COLUMN quarantined_at TEXT`,
		`ALTER TABLE experiments ADD COLUMN quarantine_since_run_id INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE experiments ADD COLUMN quarantine_floor_run_id INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE experiments ADD COLUMN probation_due_at TEXT`,
		`ALTER TABLE experiments ADD COLUMN quarantine_count INTEGER NOT NULL DEFAULT 0 CHECK (quarantine_count >= 0)`,
		`ALTER TABLE experiments ADD COLUMN quarantine_commit TEXT NOT NULL DEFAULT ''`,
	},
	{ // B2: failure classes, every failing seed, fingerprint triage notes
		`ALTER TABLE runs ADD COLUMN failure_class TEXT NOT NULL DEFAULT ''`,
		`CREATE INDEX idx_runs_fingerprint ON runs(experiment_id, failure_fingerprint)`,
		`CREATE TABLE run_failed_seeds (
			run_id     INTEGER NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
			seed       INTEGER NOT NULL,
			test       TEXT NOT NULL DEFAULT '',
			replay_cmd TEXT NOT NULL DEFAULT '',
			pin        TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (run_id, seed)
		)`,
		`CREATE TABLE fingerprint_notes (
			experiment_id INTEGER NOT NULL REFERENCES experiments(id) ON DELETE CASCADE,
			fingerprint   TEXT NOT NULL,
			state         TEXT NOT NULL CHECK (state IN ('open','triaging','fixed-in','wontfix','dup-of')),
			ref           TEXT NOT NULL DEFAULT '',
			note          TEXT NOT NULL DEFAULT '',
			updated_at    TEXT NOT NULL,
			actor         TEXT NOT NULL,
			PRIMARY KEY (experiment_id, fingerprint)
		)`,
	},
	{ // artifact binding and run identity (plan B13, B7)
		`ALTER TABLE repos ADD COLUMN artifact TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE repos ADD COLUMN artifact_store TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE runs ADD COLUMN artifact_name TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE runs ADD COLUMN artifact_commit TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE runs ADD COLUMN artifact_digest TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE runs ADD COLUMN git_dirty INTEGER NOT NULL DEFAULT 0 CHECK (git_dirty IN (0,1))`,
		`ALTER TABLE runs ADD COLUMN git_status_digest TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE runs ADD COLUMN labexp_version TEXT NOT NULL DEFAULT ''`,
	},
	{ // registry sync (plan B1): queue order, and who disabled an item
		`ALTER TABLE experiments ADD COLUMN queue_position INTEGER CHECK (queue_position IS NULL OR queue_position > 0)`,
		`ALTER TABLE experiments ADD COLUMN disabled_by TEXT NOT NULL DEFAULT '' CHECK (disabled_by IN ('','operator','registry-sync'))`,
		// Every item disabled before this migration was disabled by a person: a sync never re-enables it.
		`UPDATE experiments SET disabled_by = 'operator' WHERE enabled = 0`,
	},
	{ // B4: assertions enforcement: the mode declared and whether assertions were on
		`ALTER TABLE runs ADD COLUMN assertions_mode TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE runs ADD COLUMN assertions_on INTEGER CHECK (assertions_on IN (0, 1))`,
	},
	{ // explicit cycle scheduler (plan section 4, build item B3)
		`ALTER TABLE queue_items ADD COLUMN cycle INTEGER CHECK (cycle IS NULL OR cycle > 0)`,
		`ALTER TABLE queue_items ADD COLUMN cycle_position INTEGER CHECK (cycle_position IS NULL OR cycle_position > 0)`,
		`ALTER TABLE runs ADD COLUMN cycle INTEGER CHECK (cycle IS NULL OR cycle > 0)`,
		`ALTER TABLE runs ADD COLUMN cycle_position INTEGER CHECK (cycle_position IS NULL OR cycle_position > 0)`,
		`CREATE TABLE rotation_state (
			id          INTEGER PRIMARY KEY CHECK (id = 1),
			cycle       INTEGER NOT NULL CHECK (cycle > 0),
			state_json  TEXT NOT NULL CHECK (json_valid(state_json)),
			updated_at  TEXT NOT NULL
		)`,
	},
}

// SchemaLatest returns the highest schema version known to this binary.
func SchemaLatest() int { return len(migrations) }
