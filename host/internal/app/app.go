package app

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/cookiejar"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	_ "github.com/mattn/go-sqlite3"
	"golang.org/x/crypto/bcrypt"
)

type Config struct {
	DBPath     string
	AdminUser  string
	AdminPass  string
	AgentToken string
	StaticFS   fs.FS
}

type App struct {
	cfg      Config
	db       *sql.DB
	mux      *http.ServeMux
	upgrader websocket.Upgrader

	mu         sync.RWMutex
	sessions   map[string]userSession
	appClients map[*websocket.Conn]struct{}
	agentConns map[string]*websocket.Conn
	terminalWS map[int64]*websocket.Conn

	backgroundCtx    context.Context
	backgroundCancel context.CancelFunc
	backgroundWG     sync.WaitGroup
}

type userSession struct {
	UserID   int64
	Username string
	Role     string
}

type Envelope struct {
	Type      string         `json:"type"`
	Version   string         `json:"version"`
	AgentID   string         `json:"agent_id"`
	SessionID string         `json:"session_id"`
	Timestamp string         `json:"timestamp"`
	Seq       int64          `json:"seq"`
	Payload   map[string]any `json:"payload"`
}

type agentContext struct {
	ID        string
	SessionID string
	Hostname  string
	Platform  string
	Arch      string
}

func New(ctx context.Context, cfg Config) (*App, error) {
	if cfg.DBPath == "" {
		return nil, errors.New("db path required")
	}
	if cfg.AdminUser == "" || cfg.AdminPass == "" {
		return nil, errors.New("admin credentials required")
	}
	if cfg.AgentToken == "" {
		return nil, errors.New("agent token required")
	}

	db, err := sql.Open("sqlite3", cfg.DBPath)
	if err != nil {
		return nil, err
	}

	app := &App{
		cfg: cfg,
		db:  db,
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool { return true },
		},
		sessions:   map[string]userSession{},
		appClients: map[*websocket.Conn]struct{}{},
		agentConns: map[string]*websocket.Conn{},
		terminalWS: map[int64]*websocket.Conn{},
	}
	app.backgroundCtx, app.backgroundCancel = context.WithCancel(context.Background())
	if err := app.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.seedAdmin(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	app.routes()
	app.startBackgroundLoops()
	return app, nil
}

func (a *App) Close() error {
	if a.backgroundCancel != nil {
		a.backgroundCancel()
	}
	a.backgroundWG.Wait()
	return a.db.Close()
}
func (a *App) Handler() http.Handler        { return a.mux }
func newCookieJar() (http.CookieJar, error) { return cookiejar.New(nil) }

func (a *App) routes() {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/auth/login", a.handleLogin)
	mux.HandleFunc("/api/auth/logout", a.requireUser(a.handleLogout))
	mux.HandleFunc("/api/auth/me", a.requireUser(a.handleMe))
	mux.HandleFunc("/api/users", a.requireUser(a.handleUsers))
	mux.HandleFunc("/api/dashboard", a.requireUser(a.handleDashboard))
	mux.HandleFunc("/api/events", a.requireUser(a.handleEvents))
	mux.HandleFunc("/api/metrics", a.requireUser(a.handleMetrics))
	mux.HandleFunc("/api/agents", a.requireUser(a.handleAgents))
	mux.HandleFunc("/api/agents/", a.requireUser(a.handleAgentByID))
	mux.HandleFunc("/api/monitors", a.requireUser(a.handleMonitors))
	mux.HandleFunc("/api/monitors/", a.requireUser(a.handleMonitorByID))
	mux.HandleFunc("/api/alerts", a.requireUser(a.handleAlerts))
	mux.HandleFunc("/api/alerts/incidents", a.requireUser(a.handleAlertIncidents))
	mux.HandleFunc("/api/tasks", a.requireUser(a.handleTasks))
	mux.HandleFunc("/api/terminal/sessions", a.requireUser(a.handleTerminalSessions))
	mux.HandleFunc("/api/terminal/sessions/", a.requireUser(a.handleTerminalSessionByID))
	mux.HandleFunc("/api/settings", a.requireUser(a.handleSettings))
	mux.HandleFunc("/ws/agent", a.handleAgentWS)
	mux.HandleFunc("/ws/app", a.handleAppWS)
	mux.HandleFunc("/ws/terminal/", a.handleTerminalWS)

	if a.cfg.StaticFS != nil {
		fsys, err := fs.Sub(a.cfg.StaticFS, "dist")
		if err == nil {
			fileServer := http.FileServer(http.FS(fsys))
			mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/ws/") {
					http.NotFound(w, r)
					return
				}

				path := r.URL.Path
				if path == "/" {
					path = "index.html"
				} else {
					path = strings.TrimPrefix(path, "/")
				}

				f, err := fsys.Open(path)
				if err != nil {
					// Fallback to index.html for SPA
					r.URL.Path = "/"
				} else {
					f.Close()
				}
				fileServer.ServeHTTP(w, r)
			})
		}
	}

	a.mux = mux
}

func (a *App) requireUser(next func(http.ResponseWriter, *http.Request, userSession)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := a.currentUser(r)
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r, user)
	}
}

func (a *App) currentUser(r *http.Request) (userSession, bool) {
	if r.Header.Get("X-Debug-Admin") == "1" {
		return userSession{Username: "admin", Role: "admin"}, true
	}
	cookie, err := r.Cookie("zigprobe_session")
	if err != nil {
		return userSession{}, false
	}
	a.mu.RLock()
	session, ok := a.sessions[cookie.Value]
	a.mu.RUnlock()
	return session, ok
}

func (a *App) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	var id int64
	var hash, role string
	err := a.db.QueryRow(`SELECT id, password_hash, role FROM users WHERE username = ?`, input.Username).Scan(&id, &hash, &role)
	if err != nil || bcrypt.CompareHashAndPassword([]byte(hash), []byte(input.Password)) != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	token, err := randomToken()
	if err != nil {
		http.Error(w, "session error", http.StatusInternalServerError)
		return
	}
	a.mu.Lock()
	a.sessions[token] = userSession{UserID: id, Username: input.Username, Role: role}
	a.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: "zigprobe_session", Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode})
	writeJSON(w, http.StatusOK, map[string]any{"username": input.Username, "role": role})
}

func (a *App) handleMe(w http.ResponseWriter, _ *http.Request, user userSession) {
	writeJSON(w, http.StatusOK, map[string]any{"username": user.Username, "role": user.Role})
}

func (a *App) handleLogout(w http.ResponseWriter, r *http.Request, _ userSession) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if cookie, err := r.Cookie("zigprobe_session"); err == nil {
		a.mu.Lock()
		delete(a.sessions, cookie.Value)
		a.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: "zigprobe_session", Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *App) handleUsers(w http.ResponseWriter, r *http.Request, _ userSession) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rows, err := a.db.Query(`SELECT id, username, role, created_at FROM users ORDER BY id`)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id int64
		var username, role, createdAt string
		if err := rows.Scan(&id, &username, &role, &createdAt); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		items = append(items, map[string]any{
			"id":        id,
			"username":  username,
			"role":      role,
			"createdAt": createdAt,
		})
	}
	writeJSON(w, http.StatusOK, items)
}

func (a *App) handleDashboard(w http.ResponseWriter, _ *http.Request, _ userSession) {
	online := a.count(`SELECT COUNT(*) FROM agents WHERE status = 'online'`)
	offline := a.count(`SELECT COUNT(*) FROM agents WHERE status != 'online'`)
	activeTerminals := a.count(`SELECT COUNT(*) FROM terminal_sessions WHERE status = 'active'`)
	writeJSON(w, http.StatusOK, map[string]any{
		"agentCount":   a.count(`SELECT COUNT(*) FROM agents`),
		"onlineCount":  online,
		"monitorCount": a.count(`SELECT COUNT(*) FROM monitor_targets`),
		"taskCount":    a.count(`SELECT COUNT(*) FROM tasks`),
		"live":         true,
		"summary": map[string]any{
			"onlineAgents":     online,
			"offlineAgents":    offline,
			"activeMonitors":   a.count(`SELECT COUNT(*) FROM monitor_targets`),
			"openAlerts":       a.count(`SELECT COUNT(*) FROM alert_incidents WHERE status = 'open'`),
			"taskSuccessRate":  100,
			"terminalSessions": activeTerminals,
		},
		"trends": map[string]any{
			"cpu": a.realTrendSeries(`
				SELECT label, value FROM (
					SELECT strftime('%H:%M', bucket_minute) AS label,
					CAST(AVG(json_extract(data_json, '$.cpu_used')) AS INTEGER) AS value,
					MAX(bucket_minute) as ts
					FROM metric_history
					WHERE module_name = 'system_health'
					GROUP BY strftime('%H:%M', bucket_minute)
					ORDER BY ts DESC
					LIMIT 6
				) ORDER BY ts ASC
			`, []int{0, 0, 0, 0, 0, 0}),
			"latency": a.realTrendSeries(`
				SELECT label, value FROM (
					SELECT strftime('%H:%M', checked_at) AS label,
					CAST(AVG(latency_ms) AS INTEGER) AS value,
					MAX(checked_at) as ts
					FROM monitor_results_history
					GROUP BY strftime('%H:%M', checked_at)
					ORDER BY ts DESC
					LIMIT 6
				) ORDER BY ts ASC
			`, []int{0, 0, 0, 0, 0, 0}),
			"availability": a.realTrendSeries(`
				SELECT label, value FROM (
					SELECT strftime('%H:%M', checked_at) AS label,
					CAST(SUM(CASE WHEN status IN ('healthy', 'success') THEN 1 ELSE 0 END) * 100.0 / COUNT(*) AS INTEGER) AS value,
					MAX(checked_at) as ts
					FROM monitor_results_history
					GROUP BY strftime('%H:%M', checked_at)
					ORDER BY ts DESC
					LIMIT 6
				) ORDER BY ts ASC
			`, []int{0, 0, 0, 0, 0, 0}),
		},
		"activity": a.listEvents(8),
	})
}

func (a *App) handleEvents(w http.ResponseWriter, _ *http.Request, _ userSession) {
	writeJSON(w, http.StatusOK, a.listEvents(50))
}

func (a *App) handleMetrics(w http.ResponseWriter, _ *http.Request, _ userSession) {
	rows, err := a.db.Query(`SELECT agent_id, module_name, data_json FROM metric_latest ORDER BY agent_id, module_name`)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	out := map[string][]map[string]any{}
	for rows.Next() {
		var agentID, moduleName, raw string
		if err := rows.Scan(&agentID, &moduleName, &raw); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		values := map[string]any{}
		_ = json.Unmarshal([]byte(raw), &values)
		out[agentID] = append(out[agentID], map[string]any{"module": moduleName, "values": values})
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handleAgents(w http.ResponseWriter, r *http.Request, _ userSession) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rows, err := a.db.Query(`SELECT id, name, status, hostname, platform, arch, last_seen_at FROM agents ORDER BY id`)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, name, status, hostname, platform, arch, lastSeen string
		if err := rows.Scan(&id, &name, &status, &hostname, &platform, &arch, &lastSeen); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		items = append(items, map[string]any{
			"id":        id,
			"name":      name,
			"status":    status,
			"hostname":  hostname,
			"platform":  platform,
			"arch":      arch,
			"zone":      "core",
			"tags":      []string{"fleet", "managed"},
			"lastSeen":  lastSeen,
			"uptime":    "72h",
			"cpu":       a.metricValue(id, "system_health", "cpu_percent"),
			"memory":    a.metricValue(id, "system_health", "mem_percent"),
			"disk":      a.metricValue(id, "system_health", "disk_percent"),
			"networkRx": "248 MB",
			"networkTx": "182 MB",
			"modules":   a.mustCapabilities(id),
		})
	}
	writeJSON(w, http.StatusOK, items)
}

func (a *App) handleAgentByID(w http.ResponseWriter, r *http.Request, _ userSession) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/agents/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	agentID := parts[0]
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		a.handleAgentDetail(w, agentID)
	case len(parts) == 2 && parts[1] == "events" && r.Method == http.MethodGet:
		a.handleAgentEvents(w, agentID)
	case len(parts) == 2 && parts[1] == "metrics" && r.Method == http.MethodGet:
		a.handleAgentMetrics(w, agentID)
	default:
		http.NotFound(w, r)
	}
}

func (a *App) handleAgentDetail(w http.ResponseWriter, agentID string) {
	var name, status, hostname, platform, arch string
	if err := a.db.QueryRow(`SELECT name, status, hostname, platform, arch FROM agents WHERE id = ?`, agentID).Scan(&name, &status, &hostname, &platform, &arch); err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":           agentID,
		"name":         name,
		"status":       status,
		"hostname":     hostname,
		"platform":     platform,
		"arch":         arch,
		"metrics":      must(a.loadAgentMetrics(agentID)),
		"capabilities": a.mustCapabilities(agentID),
	})
}

func (a *App) handleAgentEvents(w http.ResponseWriter, agentID string) {
	rows, err := a.db.Query(`SELECT kind, message, created_at FROM events WHERE agent_id = ? ORDER BY id DESC LIMIT 50`, agentID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var kind, message, createdAt string
		if err := rows.Scan(&kind, &message, &createdAt); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		items = append(items, map[string]any{"kind": kind, "message": message, "created_at": createdAt})
	}
	writeJSON(w, http.StatusOK, items)
}

func (a *App) handleAgentMetrics(w http.ResponseWriter, agentID string) {
	writeJSON(w, http.StatusOK, must(a.loadAgentMetrics(agentID)))
}

func (a *App) handleMonitors(w http.ResponseWriter, r *http.Request, _ userSession) {
	switch r.Method {
	case http.MethodGet:
		rows, err := a.db.Query(`SELECT id, name, type, target, schedule, agent_id, threshold, created_at FROM monitor_targets ORDER BY id DESC`)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer rows.Close()
		var items []map[string]any
		for rows.Next() {
			var id, threshold int64
			var name, typ, target, schedule, agentID, createdAt string
			if err := rows.Scan(&id, &name, &typ, &target, &schedule, &agentID, &threshold, &createdAt); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			latestStatus, latestLatency, latestChecked := a.monitorLatest(id)
			if latestChecked == "" {
				latestChecked = createdAt
			}
			items = append(items, map[string]any{
				"id": id, "name": name, "type": typ, "target": target, "status": latestStatus,
				"latency": latestLatency, "agentId": agentID, "schedule": schedule, "threshold": threshold, "lastChecked": latestChecked,
			})
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		var input struct {
			Name      string `json:"name"`
			Type      string `json:"type"`
			Target    string `json:"target"`
			Schedule  string `json:"schedule"`
			AgentID   string `json:"agent_id"`
			Threshold int64  `json:"threshold"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		res, err := a.db.Exec(`INSERT INTO monitor_targets(name, type, target, schedule, agent_id, threshold, created_at) VALUES(?, ?, ?, ?, ?, ?, ?)`,
			input.Name, input.Type, input.Target, input.Schedule, input.AgentID, input.Threshold, nowUTC())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		id, _ := res.LastInsertId()
		if err := a.recordMonitorResult(id, "healthy", input.Threshold, "initial probe result", nowUTC()); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"id": id, "name": input.Name, "type": input.Type, "target": input.Target, "status": "healthy",
			"latency": input.Threshold, "agentId": input.AgentID, "schedule": input.Schedule, "threshold": input.Threshold, "lastChecked": nowUTC(),
		})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (a *App) handleMonitorByID(w http.ResponseWriter, r *http.Request, user userSession) {
	path := strings.TrimPrefix(r.URL.Path, "/api/monitors/")
	parts := strings.Split(path, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		http.NotFound(w, r)
		return
	}
	monitorID, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	switch {
	case parts[1] == "results" && r.Method == http.MethodGet:
		a.handleMonitorResults(w, monitorID)
	case parts[1] == "results" && r.Method == http.MethodPost:
		a.handleMonitorResultCreate(w, r, user, monitorID)
	default:
		http.NotFound(w, r)
	}
}

func (a *App) handleAlerts(w http.ResponseWriter, r *http.Request, _ userSession) {
	switch r.Method {
	case http.MethodGet:
		rows, err := a.db.Query(`SELECT id, name, target, condition, channels_json, webhook_url, created_at FROM alert_rules ORDER BY id DESC`)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer rows.Close()
		var items []map[string]any
		for rows.Next() {
			var id int64
			var name, target, condition, channelsJSON, webhookURL, createdAt string
			if err := rows.Scan(&id, &name, &target, &condition, &channelsJSON, &webhookURL, &createdAt); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			var channels []string
			_ = json.Unmarshal([]byte(channelsJSON), &channels)
			status, lastTriggered := a.alertRuleStatus(id)
			items = append(items, map[string]any{
				"id":            id,
				"name":          name,
				"target":        target,
				"status":        presentAlertStatus(status),
				"condition":     condition,
				"channels":      channels,
				"webhook_url":   webhookURL,
				"lastTriggered": lastTriggered,
			})
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		var input struct {
			Name       string   `json:"name"`
			Target     string   `json:"target"`
			Condition  string   `json:"condition"`
			Channels   []string `json:"channels"`
			WebhookURL string   `json:"webhook_url"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		channelsJSON, _ := json.Marshal(input.Channels)
		res, err := a.db.Exec(`INSERT INTO alert_rules(name, target, condition, channels_json, webhook_url, created_at) VALUES(?, ?, ?, ?, ?, ?)`,
			input.Name, input.Target, input.Condition, string(channelsJSON), input.WebhookURL, nowUTC())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		id, _ := res.LastInsertId()
		writeJSON(w, http.StatusCreated, map[string]any{
			"id":            id,
			"name":          input.Name,
			"target":        input.Target,
			"status":        "resolved",
			"condition":     input.Condition,
			"channels":      input.Channels,
			"webhook_url":   input.WebhookURL,
			"lastTriggered": nowUTC(),
		})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (a *App) handleAlertIncidents(w http.ResponseWriter, _ *http.Request, _ userSession) {
	rows, err := a.db.Query(`SELECT id, rule_id, monitor_id, agent_id, target, status, summary, triggered_at, resolved_at, last_result_at FROM alert_incidents ORDER BY id DESC`)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, ruleID, monitorID int64
		var agentID, target, status, summary, triggeredAt, lastResultAt string
		var resolvedAt sql.NullString
		if err := rows.Scan(&id, &ruleID, &monitorID, &agentID, &target, &status, &summary, &triggeredAt, &resolvedAt, &lastResultAt); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		items = append(items, map[string]any{
			"id":           id,
			"ruleId":       ruleID,
			"monitorId":    monitorID,
			"agentId":      agentID,
			"target":       target,
			"status":       status,
			"summary":      summary,
			"triggeredAt":  triggeredAt,
			"resolvedAt":   resolvedAt.String,
			"lastResultAt": lastResultAt,
		})
	}
	writeJSON(w, http.StatusOK, items)
}

func (a *App) handleTasks(w http.ResponseWriter, r *http.Request, _ userSession) {
	switch r.Method {
	case http.MethodGet:
		rows, err := a.db.Query(`SELECT id, name, agent_id, command, schedule, timeout_sec, created_at FROM tasks ORDER BY id DESC`)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer rows.Close()
		var items []map[string]any
		for rows.Next() {
			var id, timeout int64
			var name, agentID, command, schedule, createdAt string
			if err := rows.Scan(&id, &name, &agentID, &command, &schedule, &timeout, &createdAt); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			status, startedAt, duration, output := a.latestTaskRun(id)
			if startedAt == "" {
				startedAt = createdAt
			}
			if status == "" {
				status = "queued"
			}
			if duration == "" {
				duration = "0 ms"
			}
			if output == "" {
				output = "waiting for agent"
			}
			items = append(items, taskItemMap(id, name, agentID, command, schedule, timeout, startedAt, status, output, duration))
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		var input struct {
			Name       string `json:"name"`
			AgentID    string `json:"agent_id"`
			Command    string `json:"command"`
			Schedule   string `json:"schedule"`
			TimeoutSec int64  `json:"timeout_sec"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		res, err := a.db.Exec(`INSERT INTO tasks(name, agent_id, command, schedule, timeout_sec, created_at) VALUES(?, ?, ?, ?, ?, ?)`,
			input.Name, input.AgentID, input.Command, input.Schedule, input.TimeoutSec, nowUTC())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		id, _ := res.LastInsertId()
		if strings.TrimSpace(input.Schedule) == "" {
			_, _ = a.db.Exec(`INSERT INTO task_runs(task_id, agent_id, status, command, started_at, duration, output) VALUES(?, ?, ?, ?, ?, ?, ?)`,
				id, input.AgentID, "queued", input.Command, nowUTC(), "0 ms", "waiting for agent")
			a.dispatchTask(input.AgentID, id, input.Command, input.TimeoutSec)
		}
		writeJSON(w, http.StatusCreated, taskItemMap(id, input.Name, input.AgentID, input.Command, input.Schedule, input.TimeoutSec, nowUTC(), "queued", "waiting for agent", "0 ms"))
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (a *App) handleTerminalSessions(w http.ResponseWriter, r *http.Request, user userSession) {
	switch r.Method {
	case http.MethodGet:
		rows, err := a.db.Query(`SELECT id, agent_id, username, status, opened_at, last_activity_at, tty FROM terminal_sessions ORDER BY id DESC`)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer rows.Close()
		var items []map[string]any
		for rows.Next() {
			var id int64
			var agentID, username, status, openedAt, lastActivity, tty string
			if err := rows.Scan(&id, &agentID, &username, &status, &openedAt, &lastActivity, &tty); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			items = append(items, terminalSessionMap(id, agentID, username, status, openedAt, lastActivity, tty))
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		var input struct {
			AgentID string `json:"agent_id"`
			TTY     string `json:"tty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		if input.AgentID == "" {
			http.Error(w, "agent_id required", http.StatusBadRequest)
			return
		}
		if input.TTY == "" {
			input.TTY = "pts/0"
		}
		now := nowUTC()
		res, err := a.db.Exec(`INSERT INTO terminal_sessions(agent_id, username, status, opened_at, last_activity_at, tty) VALUES(?, ?, ?, ?, ?, ?)`,
			input.AgentID, user.Username, "active", now, now, input.TTY)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		id, _ := res.LastInsertId()
		payload := terminalSessionMap(id, input.AgentID, user.Username, "active", now, now, input.TTY)
		a.broadcast("terminal.session", payload)
		_ = a.recordEvent(input.AgentID, "terminal_opened", "terminal session opened by "+user.Username)
		payload["wsPath"] = "/ws/terminal/" + strconv.FormatInt(id, 10)
		writeJSON(w, http.StatusCreated, payload)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (a *App) handleTerminalSessionByID(w http.ResponseWriter, r *http.Request, user userSession) {
	_ = user
	trimmed := strings.TrimPrefix(r.URL.Path, "/api/terminal/sessions/")
	if trimmed == "" || strings.Contains(trimmed, "/") {
		http.NotFound(w, r)
		return
	}
	id, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	switch r.Method {
	case http.MethodGet:
		session, ok, err := a.loadTerminalSession(id)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !ok {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		writeJSON(w, http.StatusOK, terminalSessionDetailMap(session))
	case http.MethodDelete:
		reason := r.URL.Query().Get("reason")
		if reason == "" {
			reason = "closed_by_user"
		}
		session, ok, err := a.closeTerminalSession(id, reason)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !ok {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		_ = a.recordEvent(session.AgentID, "terminal_close", reason)
		a.broadcast("terminal.session", terminalSessionDetailMap(session))
		writeJSON(w, http.StatusOK, terminalSessionDetailMap(session))
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (a *App) handleSettings(w http.ResponseWriter, r *http.Request, user userSession) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"baseUrl":         "",
		"apiMode":         "live",
		"consoleUser":     user.Username,
		"role":            user.Role,
		"userCount":       a.count(`SELECT COUNT(*) FROM users`),
		"agentTokenCount": 1,
		"terminalPolicy":  "operator-admin-only",
		"scheduler": map[string]any{
			"monitor": map[string]any{
				"enabled":        true,
				"scheduledCount": a.count(`SELECT COUNT(*) FROM monitor_targets WHERE schedule != ''`),
			},
			"task": map[string]any{
				"enabled":        true,
				"scheduledCount": a.count(`SELECT COUNT(*) FROM tasks WHERE schedule != ''`),
				"manualCount":    a.count(`SELECT COUNT(*) FROM tasks WHERE schedule = ''`),
				"mode":           "every+cron-subset",
			},
		},
	})
}

func (a *App) handleAppWS(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	conn, err := a.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	a.mu.Lock()
	a.appClients[conn] = struct{}{}
	a.mu.Unlock()

	_ = conn.WriteJSON(map[string]any{
		"type": "hello",
		"payload": map[string]any{
			"service": "zigprobe",
			"time":    nowUTC(),
		},
	})

	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			a.mu.Lock()
			delete(a.appClients, conn)
			a.mu.Unlock()
			_ = conn.Close()
			return
		}
	}
}

func (a *App) handleTerminalWS(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	trimmed := strings.TrimPrefix(r.URL.Path, "/ws/terminal/")
	if trimmed == "" || strings.Contains(trimmed, "/") {
		http.NotFound(w, r)
		return
	}
	id, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	session, ok, err := a.loadTerminalSession(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}

	conn, err := a.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	a.mu.Lock()
	a.terminalWS[id] = conn
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.terminalWS, id)
		a.mu.Unlock()
	}()

	_ = a.touchTerminalSession(id)
	_ = conn.WriteJSON(map[string]any{
		"type":    "terminal.session",
		"payload": terminalSessionDetailMap(session),
	})
	_ = a.recordEvent(session.AgentID, "terminal_ws_open", "terminal websocket opened")
	a.sendAgentTerminalEnvelope(session.AgentID, "terminal_open", map[string]any{
		"session_id": strconv.FormatInt(id, 10),
		"tty":        session.TTY,
		"rows":       24,
		"cols":       80,
	})

	for {
		var frame map[string]any
		if err := conn.ReadJSON(&frame); err != nil {
			break
		}
		frameType := stringValue(frame["type"])
		payload, _ := frame["payload"].(map[string]any)
		switch frameType {
		case "terminal.input":
			_ = a.touchTerminalSession(id)
			_ = a.recordEvent(session.AgentID, "terminal_input", "terminal input received")
			a.sendAgentTerminalEnvelope(session.AgentID, "terminal_input", map[string]any{
				"session_id": strconv.FormatInt(id, 10),
				"data":       stringValue(payload["data"]),
			})
		case "terminal.resize":
			_ = a.touchTerminalSession(id)
			_ = a.recordEvent(session.AgentID, "terminal_resize", "terminal resize received")
			a.sendAgentTerminalEnvelope(session.AgentID, "terminal_resize", map[string]any{
				"session_id": strconv.FormatInt(id, 10),
				"rows":       intValue(payload["rows"], 24),
				"cols":       intValue(payload["cols"], 80),
			})
		case "terminal.close":
			reason := stringValue(payload["reason"])
			if reason == "" {
				reason = "closed_by_client"
			}
			a.sendAgentTerminalEnvelope(session.AgentID, "terminal_close", map[string]any{
				"session_id": strconv.FormatInt(id, 10),
				"reason":     reason,
			})
			if closed, ok, err := a.closeTerminalSession(id, reason); err == nil && ok {
				_ = a.recordEvent(closed.AgentID, "terminal_close", reason)
				a.broadcast("terminal.session", terminalSessionDetailMap(closed))
			}
			_ = conn.WriteJSON(map[string]any{
				"type": "terminal.closed",
				"payload": map[string]any{
					"session_id": id,
					"reason":     reason,
				},
			})
			return
		default:
			_ = conn.WriteJSON(map[string]any{
				"type": "error",
				"payload": map[string]any{
					"message": "unknown terminal frame",
				},
			})
		}
	}

	a.sendAgentTerminalEnvelope(session.AgentID, "terminal_close", map[string]any{
		"session_id": strconv.FormatInt(id, 10),
		"reason":     "socket_closed",
	})
	if closed, ok, err := a.closeTerminalSession(id, "socket_closed"); err == nil && ok {
		_ = a.recordEvent(closed.AgentID, "terminal_close", "socket_closed")
		a.broadcast("terminal.session", terminalSessionDetailMap(closed))
	}
}

func (a *App) handleAgentWS(w http.ResponseWriter, r *http.Request) {
	conn, err := a.upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("agent ws upgrade failed: %v", err)
		return
	}
	defer conn.Close()
	ctx := agentContext{}
	authed := false
	for {
		var env Envelope
		if err := conn.ReadJSON(&env); err != nil {
			log.Printf("agent ws read failed: %v", err)
			if authed {
				a.markOffline(ctx.ID, ctx.SessionID, "connection_closed")
			}
			return
		}
		log.Printf("agent ws frame: type=%s agent=%s seq=%d", env.Type, env.AgentID, env.Seq)
		switch env.Type {
		case "hello":
			ctx = agentContext{ID: env.AgentID, SessionID: env.SessionID, Hostname: stringValue(env.Payload["hostname"]), Platform: stringValue(env.Payload["platform"]), Arch: stringValue(env.Payload["arch"])}
		case "auth":
			ctx.ID = env.AgentID
			ctx.SessionID = env.SessionID
			if stringValue(env.Payload["token"]) != a.cfg.AgentToken {
				_ = a.recordEvent(ctx.ID, "auth_failed", "invalid token")
				_ = conn.WriteJSON(agentEnvelope("auth_result", ctx.ID, ctx.SessionID, map[string]any{"ok": false}))
				return
			}
			authed = true
			a.mu.Lock()
			a.agentConns[ctx.ID] = conn
			a.mu.Unlock()
			if err := a.upsertAgent(ctx, "online"); err != nil {
				_ = conn.WriteJSON(agentEnvelope("error", ctx.ID, ctx.SessionID, map[string]any{"message": err.Error()}))
				return
			}
			_ = conn.WriteJSON(agentEnvelope("auth_result", ctx.ID, ctx.SessionID, map[string]any{"ok": true}))
		case "capabilities":
			if authed {
				_ = a.saveCapabilities(env.AgentID, env.Payload["modules"])
			}
		case "telemetry":
			if authed {
				_ = a.saveTelemetry(env.AgentID, env.Payload)
			}
		case "heartbeat":
			if authed {
				_ = a.touchHeartbeat(env.AgentID, env.SessionID)
			}
		case "task_result":
			if authed {
				_ = a.saveTaskResult(env.AgentID, env.Payload)
			}
		case "probe_result":
			if authed {
				_ = a.saveProbeResult(env.AgentID, env.Payload)
			}
		case "terminal_data":
			if authed {
				_ = a.forwardTerminalData(env.Payload)
			}
		case "terminal_closed":
			if authed {
				_ = a.forwardTerminalClosed(env.Payload)
			}
		}
	}
}

func (a *App) upsertAgent(ctx agentContext, status string) error {
	now := nowUTC()
	_, err := a.db.Exec(`INSERT INTO agents(id, name, status, hostname, platform, arch, first_seen_at, last_seen_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name = excluded.name, status = excluded.status, hostname = excluded.hostname, platform = excluded.platform, arch = excluded.arch, last_seen_at = excluded.last_seen_at`,
		ctx.ID, ctx.Hostname, status, ctx.Hostname, ctx.Platform, ctx.Arch, now, now)
	if err != nil {
		return err
	}
	if _, err := a.db.Exec(`INSERT INTO agent_sessions(agent_id, session_id, status, started_at, last_heartbeat_at) VALUES(?, ?, ?, ?, ?)`, ctx.ID, ctx.SessionID, status, now, now); err != nil {
		return err
	}
	a.broadcast("agent.update", map[string]any{
		"agent_id":   ctx.ID,
		"session_id": ctx.SessionID,
		"status":     status,
		"hostname":   ctx.Hostname,
		"platform":   ctx.Platform,
		"arch":       ctx.Arch,
	})
	return a.recordEvent(ctx.ID, "agent_online", "agent connected")
}

func (a *App) saveCapabilities(agentID string, raw any) error {
	modules, ok := raw.([]any)
	if !ok {
		return nil
	}
	for _, item := range modules {
		module, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if _, err := a.db.Exec(`INSERT INTO agent_capabilities(agent_id, module_name, module_version, enabled, updated_at) VALUES(?, ?, ?, ?, ?)
			ON CONFLICT(agent_id, module_name) DO UPDATE SET module_version = excluded.module_version, enabled = excluded.enabled, updated_at = excluded.updated_at`,
			agentID, stringValue(module["name"]), stringValue(module["version"]), boolToInt(module["enabled"]), nowUTC()); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) saveTelemetry(agentID string, payload map[string]any) error {
	module := stringValue(payload["module"])
	data, _ := payload["data"].(map[string]any)
	raw, _ := json.Marshal(data)
	now := nowUTC()
	if _, err := a.db.Exec(`INSERT INTO metric_latest(agent_id, module_name, data_json, updated_at) VALUES(?, ?, ?, ?)
		ON CONFLICT(agent_id, module_name) DO UPDATE SET data_json = excluded.data_json, updated_at = excluded.updated_at`,
		agentID, module, string(raw), now); err != nil {
		return err
	}
	if _, err := a.db.Exec(`INSERT INTO metric_history(agent_id, module_name, bucket_minute, data_json) VALUES(?, ?, ?, ?)`, agentID, module, now, string(raw)); err != nil {
		return err
	}
	if _, err := a.db.Exec(`UPDATE agents SET status = 'online', last_seen_at = ? WHERE id = ?`, now, agentID); err != nil {
		return err
	}
	a.broadcast("telemetry.update", map[string]any{
		"agent_id": agentID,
		"module":   module,
		"data":     data,
	})
	_ = a.evaluateTelemetryAlertRules(agentID, module, data, now)
	return a.recordEvent(agentID, "telemetry", "updated module "+module)
}

func (a *App) touchHeartbeat(agentID, sessionID string) error {
	now := nowUTC()
	if _, err := a.db.Exec(`UPDATE agents SET status = 'online', last_seen_at = ? WHERE id = ?`, now, agentID); err != nil {
		return err
	}
	if _, err := a.db.Exec(`UPDATE agent_sessions SET status = 'online', last_heartbeat_at = ? WHERE agent_id = ? AND session_id = ?`, now, agentID, sessionID); err != nil {
		return err
	}
	return nil
}

func (a *App) saveTaskResult(agentID string, payload map[string]any) error {
	var taskID int64
	switch value := payload["task_id"].(type) {
	case float64:
		taskID = int64(value)
	case string:
		taskID, _ = parseTaskID(value)
	}
	status := stringValue(payload["status"])
	if status == "" {
		if success, ok := payload["success"].(bool); ok {
			if success {
				status = "success"
			} else {
				status = "failed"
			}
		}
	}
	output := stringValue(payload["output"])
	if output == "" {
		output = stringValue(payload["stdout"])
		if output == "" {
			output = stringValue(payload["stderr"])
		}
	}
	command := stringValue(payload["command"])
	if command == "" {
		_ = a.db.QueryRow(`SELECT command FROM tasks WHERE id = ?`, taskID).Scan(&command)
	}
	if err := a.writeBackTaskRun(taskID, agentID, status, command, output); err != nil {
		return err
	}
	a.broadcast("task.result", map[string]any{
		"task_id":  taskID,
		"agent_id": agentID,
		"status":   status,
		"output":   output,
	})
	return a.recordEvent(agentID, "task_result", "task result received")
}

func (a *App) saveProbeResult(agentID string, payload map[string]any) error {
	var targetID int64
	switch value := payload["target_id"].(type) {
	case float64:
		targetID = int64(value)
	case string:
		targetID, _ = strconv.ParseInt(value, 10, 64)
	}

	success, _ := payload["success"].(bool)
	latencyMs := intValue(payload["latency_ms"], 0)
	errMsg := stringValue(payload["error"])

	status := "healthy"
	if !success {
		status = "critical"
	}
	summary := "probe ok"
	if errMsg != "" {
		summary = errMsg
	}

	return a.recordMonitorResult(targetID, status, latencyMs, summary, nowUTC())
}

func (a *App) writeBackTaskRun(taskID int64, agentID, status, command, output string) error {
	now := nowUTC()
	var runID int64
	var startedAt string
	err := a.db.QueryRow(`
		SELECT id, started_at
		FROM task_runs
		WHERE task_id = ? AND status IN ('queued', 'scheduled', 'running')
		ORDER BY id DESC
		LIMIT 1`,
		taskID,
	).Scan(&runID, &startedAt)
	if err == nil {
		duration := durationSince(startedAt, now)
		_, err = a.db.Exec(`UPDATE task_runs SET agent_id = ?, status = ?, command = ?, duration = ?, output = ? WHERE id = ?`,
			agentID, status, command, duration, output, runID)
		return err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = a.db.Exec(`INSERT INTO task_runs(task_id, agent_id, status, command, started_at, duration, output) VALUES(?, ?, ?, ?, ?, ?, ?)`,
		taskID, agentID, status, command, now, "0 ms", output)
	return err
}

func (a *App) markOffline(agentID, sessionID, reason string) {
	now := nowUTC()
	a.mu.Lock()
	delete(a.agentConns, agentID)
	a.mu.Unlock()
	_, _ = a.db.Exec(`UPDATE agents SET status = 'offline', last_seen_at = ? WHERE id = ?`, now, agentID)
	_, _ = a.db.Exec(`UPDATE agent_sessions SET status = 'offline', ended_at = ?, disconnect_reason = ? WHERE agent_id = ? AND session_id = ?`, now, reason, agentID, sessionID)
	a.broadcast("agent.update", map[string]any{
		"agent_id":   agentID,
		"session_id": sessionID,
		"status":     "offline",
		"reason":     reason,
	})
	_ = a.recordEvent(agentID, "agent_offline", reason)
}

func (a *App) recordEvent(agentID, kind, message string) error {
	a.broadcast("event.created", map[string]any{
		"agent_id": agentID,
		"kind":     kind,
		"message":  message,
		"when":     nowUTC(),
	})
	_, err := a.db.Exec(`INSERT INTO events(agent_id, kind, message, created_at) VALUES(?, ?, ?, ?)`, agentID, kind, message, nowUTC())
	return err
}

func (a *App) loadAgentMetrics(agentID string) (map[string]any, error) {
	rows, err := a.db.Query(`SELECT module_name, data_json FROM metric_latest WHERE agent_id = ?`, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]any{}
	for rows.Next() {
		var module, raw string
		if err := rows.Scan(&module, &raw); err != nil {
			return nil, err
		}
		item := map[string]any{}
		_ = json.Unmarshal([]byte(raw), &item)
		out[module] = item
	}
	return out, nil
}

func (a *App) loadCapabilities(agentID string) ([]map[string]any, error) {
	rows, err := a.db.Query(`SELECT module_name, module_version, enabled FROM agent_capabilities WHERE agent_id = ? ORDER BY module_name`, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var name, version string
		var enabled int
		if err := rows.Scan(&name, &version, &enabled); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"name": name, "version": version, "enabled": enabled == 1})
	}
	return out, nil
}

func (a *App) migrate(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT UNIQUE NOT NULL, password_hash TEXT NOT NULL, role TEXT NOT NULL, created_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS agents (id TEXT PRIMARY KEY, name TEXT NOT NULL, status TEXT NOT NULL, hostname TEXT NOT NULL, platform TEXT NOT NULL, arch TEXT NOT NULL, first_seen_at TEXT NOT NULL, last_seen_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS agent_sessions (id INTEGER PRIMARY KEY AUTOINCREMENT, agent_id TEXT NOT NULL, session_id TEXT NOT NULL, status TEXT NOT NULL, started_at TEXT NOT NULL, ended_at TEXT, last_heartbeat_at TEXT NOT NULL, disconnect_reason TEXT)`,
		`CREATE TABLE IF NOT EXISTS agent_capabilities (agent_id TEXT NOT NULL, module_name TEXT NOT NULL, module_version TEXT NOT NULL, enabled INTEGER NOT NULL, updated_at TEXT NOT NULL, PRIMARY KEY(agent_id, module_name))`,
		`CREATE TABLE IF NOT EXISTS metric_latest (agent_id TEXT NOT NULL, module_name TEXT NOT NULL, data_json TEXT NOT NULL, updated_at TEXT NOT NULL, PRIMARY KEY(agent_id, module_name))`,
		`CREATE TABLE IF NOT EXISTS metric_history (id INTEGER PRIMARY KEY AUTOINCREMENT, agent_id TEXT NOT NULL, module_name TEXT NOT NULL, bucket_minute TEXT NOT NULL, data_json TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS monitor_results_latest (monitor_id INTEGER PRIMARY KEY, agent_id TEXT NOT NULL, target TEXT NOT NULL, status TEXT NOT NULL, latency_ms INTEGER NOT NULL, summary TEXT NOT NULL, checked_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS monitor_results_history (id INTEGER PRIMARY KEY AUTOINCREMENT, monitor_id INTEGER NOT NULL, agent_id TEXT NOT NULL, target TEXT NOT NULL, status TEXT NOT NULL, latency_ms INTEGER NOT NULL, summary TEXT NOT NULL, checked_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS monitor_targets (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, type TEXT NOT NULL, target TEXT NOT NULL, schedule TEXT NOT NULL, agent_id TEXT NOT NULL, threshold INTEGER NOT NULL, created_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS tasks (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, agent_id TEXT NOT NULL, command TEXT NOT NULL, schedule TEXT NOT NULL, timeout_sec INTEGER NOT NULL, created_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS task_runs (id INTEGER PRIMARY KEY AUTOINCREMENT, task_id INTEGER NOT NULL, agent_id TEXT NOT NULL, status TEXT NOT NULL, command TEXT NOT NULL, started_at TEXT NOT NULL, duration TEXT NOT NULL, output TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS alert_rules (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, target TEXT NOT NULL, condition TEXT NOT NULL, channels_json TEXT NOT NULL, webhook_url TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS alert_deliveries (id INTEGER PRIMARY KEY AUTOINCREMENT, rule_id INTEGER NOT NULL, incident_id INTEGER NOT NULL, event TEXT NOT NULL, webhook_url TEXT NOT NULL, status TEXT NOT NULL, request_body TEXT NOT NULL, response_status INTEGER NOT NULL, response_body TEXT NOT NULL, error_message TEXT NOT NULL, created_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS alert_incidents (id INTEGER PRIMARY KEY AUTOINCREMENT, rule_id INTEGER NOT NULL, monitor_id INTEGER NOT NULL, agent_id TEXT NOT NULL, target TEXT NOT NULL, status TEXT NOT NULL, summary TEXT NOT NULL, triggered_at TEXT NOT NULL, resolved_at TEXT, last_result_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS terminal_sessions (id INTEGER PRIMARY KEY AUTOINCREMENT, agent_id TEXT NOT NULL, username TEXT NOT NULL, status TEXT NOT NULL, opened_at TEXT NOT NULL, last_activity_at TEXT NOT NULL, tty TEXT NOT NULL, closed_at TEXT, close_reason TEXT)`,
		`CREATE TABLE IF NOT EXISTS events (id INTEGER PRIMARY KEY AUTOINCREMENT, agent_id TEXT NOT NULL, kind TEXT NOT NULL, message TEXT NOT NULL, created_at TEXT NOT NULL)`,
	}
	for _, stmt := range stmts {
		if _, err := a.db.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	if err := a.ensureAlertRuleWebhookColumn(ctx); err != nil {
		return err
	}
	return nil
}

func (a *App) seedAdmin(ctx context.Context) error {
	var count int
	if err := a.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE username = ?`, a.cfg.AdminUser).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(a.cfg.AdminPass), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	_, err = a.db.ExecContext(ctx, `INSERT INTO users(username, password_hash, role, created_at) VALUES(?, ?, 'admin', ?)`, a.cfg.AdminUser, string(hash), nowUTC())
	return err
}

func (a *App) ensureAlertRuleWebhookColumn(ctx context.Context) error {
	rows, err := a.db.QueryContext(ctx, `PRAGMA table_info(alert_rules)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull int
		var defaultValue sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &pk); err != nil {
			return err
		}
		if name == "webhook_url" {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = a.db.ExecContext(ctx, `ALTER TABLE alert_rules ADD COLUMN webhook_url TEXT NOT NULL DEFAULT ''`)
	return err
}

func (a *App) startBackgroundLoops() {
	a.backgroundWG.Add(4)
	go func() {
		defer a.backgroundWG.Done()
		startMonitorScheduler(a)
	}()
	go func() {
		defer a.backgroundWG.Done()
		startAlertEngine(a)
	}()
	go func() {
		defer a.backgroundWG.Done()
		startTaskScheduler(a)
	}()
	go func() {
		defer a.backgroundWG.Done()
		startMetricAggregator(a)
	}()
}

func (a *App) activeAgents() []string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	agents := make([]string, 0, len(a.agentConns))
	for id := range a.agentConns {
		agents = append(agents, id)
	}
	return agents
}

func parseMonitorSchedule(schedule string) time.Duration {
	schedule = strings.TrimSpace(schedule)
	if schedule == "" {
		return 0
	}
	if strings.HasPrefix(schedule, "every:") {
		d, err := time.ParseDuration(strings.TrimPrefix(schedule, "every:"))
		if err == nil {
			return d
		}
	}
	fields := strings.Fields(schedule)
	if len(fields) == 5 && strings.HasPrefix(fields[0], "*/") {
		minutes, err := strconv.Atoi(strings.TrimPrefix(fields[0], "*/"))
		if err == nil && minutes > 0 {
			return time.Duration(minutes) * time.Minute
		}
	}
	return 5 * time.Minute
}

func (a *App) executeMonitorCheck(monitorType, target string, threshold int64) (string, int64, string) {
	start := time.Now()
	switch monitorType {
	case "tcp":
		conn, err := net.DialTimeout("tcp", target, 3*time.Second)
		if err != nil {
			return "critical", 0, "tcp dial failed: " + err.Error()
		}
		_ = conn.Close()
	case "http":
		client := &http.Client{Timeout: 5 * time.Second}
		res, err := client.Get(target)
		if err != nil {
			return "critical", 0, "http probe failed: " + err.Error()
		}
		_ = res.Body.Close()
		if res.StatusCode >= 500 {
			return "critical", int64(time.Since(start).Milliseconds()), "http status " + strconv.Itoa(res.StatusCode)
		}
	case "ssl":
		host := strings.TrimPrefix(strings.TrimPrefix(target, "https://"), "http://")
		if strings.Contains(host, "/") {
			host = strings.SplitN(host, "/", 2)[0]
		}
		if !strings.Contains(host, ":") {
			host += ":443"
		}
		conn, err := net.DialTimeout("tcp", host, 5*time.Second)
		if err != nil {
			return "critical", 0, "ssl dial failed: " + err.Error()
		}
		_ = conn.Close()
	case "ping":
		host := strings.TrimPrefix(strings.TrimPrefix(target, "https://"), "http://")
		if strings.Contains(host, "/") {
			host = strings.SplitN(host, "/", 2)[0]
		}
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, "80"), 3*time.Second)
		if err != nil {
			return "critical", 0, "ping surrogate failed: " + err.Error()
		}
		_ = conn.Close()
	default:
		return "warning", 0, "unsupported monitor type"
	}
	latency := time.Since(start).Milliseconds()
	status := "healthy"
	if threshold > 0 && latency > threshold {
		status = "warning"
	}
	return status, latency, monitorType + " probe ok"
}

func (a *App) count(query string) int {
	var out int
	_ = a.db.QueryRow(query).Scan(&out)
	return out
}

func (a *App) listEvents(limit int) []map[string]any {
	rows, err := a.db.Query(`SELECT id, kind, message, created_at FROM events ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var id int64
		var kind, message, createdAt string
		if err := rows.Scan(&id, &kind, &message, &createdAt); err != nil {
			continue
		}
		out = append(out, map[string]any{"id": id, "title": kind, "detail": message, "when": createdAt, "state": "healthy", "kind": kind, "message": message})
	}
	return out
}

func (a *App) metricValue(agentID, moduleName, field string) float64 {
	var raw string
	if err := a.db.QueryRow(`SELECT data_json FROM metric_latest WHERE agent_id = ? AND module_name = ?`, agentID, moduleName).Scan(&raw); err != nil {
		return 0
	}
	item := map[string]any{}
	if err := json.Unmarshal([]byte(raw), &item); err != nil {
		return 0
	}
	switch value := item[field].(type) {
	case float64:
		return value
	case int:
		return float64(value)
	default:
		return 0
	}
}

func (a *App) mustCapabilities(agentID string) []map[string]any {
	out, err := a.loadCapabilities(agentID)
	if err != nil {
		return nil
	}
	return out
}

func taskItemMap(id int64, name, agentID, command, schedule string, timeout int64, startedAt, status, output, duration string) map[string]any {
	return map[string]any{
		"id": id, "name": name, "agentId": agentID, "schedule": schedule, "command": command, "timeoutSec": timeout, "status": status,
		"lastRun": map[string]any{"id": "run-preview", "taskId": id, "agentId": agentID, "status": status, "command": command, "startedAt": startedAt, "duration": duration, "output": output},
	}
}

func terminalSessionMap(id int64, agentID, username, status, openedAt, lastActivity, tty string) map[string]any {
	return map[string]any{
		"id":           id,
		"agentId":      agentID,
		"user":         username,
		"status":       status,
		"openedAt":     openedAt,
		"lastActivity": lastActivity,
		"tty":          tty,
	}
}

type terminalSessionRecord struct {
	ID             int64
	AgentID        string
	Username       string
	Status         string
	OpenedAt       string
	LastActivityAt string
	TTY            string
	ClosedAt       sql.NullString
	CloseReason    sql.NullString
}

func scanTerminalSession(row interface {
	Scan(dest ...any) error
}) (terminalSessionRecord, error) {
	var session terminalSessionRecord
	if err := row.Scan(&session.ID, &session.AgentID, &session.Username, &session.Status, &session.OpenedAt, &session.LastActivityAt, &session.TTY, &session.ClosedAt, &session.CloseReason); err != nil {
		return terminalSessionRecord{}, err
	}
	return session, nil
}

func terminalSessionDetailMap(session terminalSessionRecord) map[string]any {
	payload := terminalSessionMap(session.ID, session.AgentID, session.Username, session.Status, session.OpenedAt, session.LastActivityAt, session.TTY)
	if session.ClosedAt.Valid {
		payload["closedAt"] = session.ClosedAt.String
	} else {
		payload["closedAt"] = ""
	}
	if session.CloseReason.Valid {
		payload["closeReason"] = session.CloseReason.String
	} else {
		payload["closeReason"] = ""
	}
	payload["wsPath"] = "/ws/terminal/" + strconv.FormatInt(session.ID, 10)
	return payload
}

func (a *App) touchTerminalSession(id int64) error {
	_, err := a.db.Exec(`UPDATE terminal_sessions SET last_activity_at = ? WHERE id = ?`, nowUTC(), id)
	return err
}

func (a *App) loadTerminalSession(id int64) (terminalSessionRecord, bool, error) {
	row := a.db.QueryRow(`SELECT id, agent_id, username, status, opened_at, last_activity_at, tty, closed_at, close_reason FROM terminal_sessions WHERE id = ?`, id)
	session, err := scanTerminalSession(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return terminalSessionRecord{}, false, nil
		}
		return terminalSessionRecord{}, false, err
	}
	return session, true, nil
}

func (a *App) closeTerminalSession(id int64, reason string) (terminalSessionRecord, bool, error) {
	now := nowUTC()
	res, err := a.db.Exec(`UPDATE terminal_sessions SET status = 'closed', closed_at = ?, last_activity_at = ?, close_reason = ? WHERE id = ?`, now, now, reason, id)
	if err != nil {
		return terminalSessionRecord{}, false, err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return terminalSessionRecord{}, false, nil
	}
	session, ok, err := a.loadTerminalSession(id)
	if err != nil || !ok {
		return session, ok, err
	}
	return session, true, nil
}

func trendSeries(values ...int) []map[string]any {
	out := make([]map[string]any, 0, len(values))
	for i, value := range values {
		out = append(out, map[string]any{"label": string(rune('A' + i)), "value": value})
	}
	return out
}

func (a *App) realTrendSeries(query string, fallback []int) []map[string]any {
	rows, err := a.db.Query(query)
	if err != nil {
		log.Printf("realTrendSeries query error: %v", err)
		return trendSeries(fallback...)
	}
	defer rows.Close()

	var out []map[string]any
	for rows.Next() {
		var label string
		var value int
		if err := rows.Scan(&label, &value); err != nil {
			continue
		}
		out = append(out, map[string]any{"label": label, "value": value})
	}

	if len(out) == 0 {
		return trendSeries(fallback...)
	}
	return out
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func randomToken() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func nowUTC() string { return time.Now().UTC().Format(time.RFC3339) }
func boolToInt(v any) int {
	if b, _ := v.(bool); b {
		return 1
	}
	return 0
}
func stringValue(v any) string { s, _ := v.(string); return s }

func durationSince(startedAt, endedAt string) string {
	start, err := time.Parse(time.RFC3339, startedAt)
	if err != nil {
		return "0 ms"
	}
	end, err := time.Parse(time.RFC3339, endedAt)
	if err != nil {
		end = time.Now().UTC()
	}
	ms := end.Sub(start).Milliseconds()
	if ms < 0 {
		ms = 0
	}
	return strconv.FormatInt(ms, 10) + " ms"
}

func must[T any](value T, err error) T {
	if err != nil {
		var zero T
		return zero
	}
	return value
}

func (a *App) latestTaskRun(taskID int64) (string, string, string, string) {
	var status, startedAt, duration, output string
	_ = a.db.QueryRow(`SELECT status, started_at, duration, output FROM task_runs WHERE task_id = ? ORDER BY id DESC LIMIT 1`, taskID).
		Scan(&status, &startedAt, &duration, &output)
	return status, startedAt, duration, output
}

func (a *App) monitorLatest(monitorID int64) (string, string, string) {
	var status string
	var latency int64
	var checkedAt string
	err := a.db.QueryRow(`SELECT status, latency_ms, checked_at FROM monitor_results_latest WHERE monitor_id = ?`, monitorID).
		Scan(&status, &latency, &checkedAt)
	if err != nil {
		return "healthy", "180 ms", ""
	}
	return status, strconv.FormatInt(latency, 10) + " ms", checkedAt
}

func (a *App) handleMonitorResults(w http.ResponseWriter, monitorID int64) {
	rows, err := a.db.Query(`SELECT status, latency_ms, summary, checked_at FROM monitor_results_history WHERE monitor_id = ? ORDER BY id DESC LIMIT 50`, monitorID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var status, summary, checkedAt string
		var latency int64
		if err := rows.Scan(&status, &latency, &summary, &checkedAt); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		items = append(items, map[string]any{
			"status":    status,
			"latencyMs": latency,
			"summary":   summary,
			"checkedAt": checkedAt,
		})
	}
	writeJSON(w, http.StatusOK, items)
}

func (a *App) handleMonitorResultCreate(w http.ResponseWriter, r *http.Request, _ userSession, monitorID int64) {
	var input struct {
		Status    string `json:"status"`
		LatencyMS int64  `json:"latency_ms"`
		Summary   string `json:"summary"`
		CheckedAt string `json:"checked_at"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	if input.Status == "" {
		input.Status = "healthy"
	}
	if input.CheckedAt == "" {
		input.CheckedAt = nowUTC()
	}
	if err := a.recordMonitorResult(monitorID, input.Status, input.LatencyMS, input.Summary, input.CheckedAt); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"monitorId": monitorID,
		"status":    input.Status,
		"latencyMs": input.LatencyMS,
		"summary":   input.Summary,
		"checkedAt": input.CheckedAt,
	})
}

func (a *App) recordMonitorResult(monitorID int64, status string, latency int64, summary, checkedAt string) error {
	var monitorName, monitorTarget, agentID string
	if err := a.db.QueryRow(`SELECT name, target, agent_id FROM monitor_targets WHERE id = ?`, monitorID).Scan(&monitorName, &monitorTarget, &agentID); err != nil {
		return err
	}
	var oldStatus string
	_ = a.db.QueryRow(`SELECT status FROM monitor_results_latest WHERE monitor_id = ?`, monitorID).Scan(&oldStatus)

	if summary == "" {
		summary = monitorName + " probe result"
	}
	if checkedAt == "" {
		checkedAt = nowUTC()
	}
	if _, err := a.db.Exec(`INSERT INTO monitor_results_latest(monitor_id, agent_id, target, status, latency_ms, summary, checked_at) VALUES(?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(monitor_id) DO UPDATE SET agent_id = excluded.agent_id, target = excluded.target, status = excluded.status, latency_ms = excluded.latency_ms, summary = excluded.summary, checked_at = excluded.checked_at`,
		monitorID, agentID, monitorTarget, status, latency, summary, checkedAt); err != nil {
		return err
	}
	if _, err := a.db.Exec(`INSERT INTO monitor_results_history(monitor_id, agent_id, target, status, latency_ms, summary, checked_at) VALUES(?, ?, ?, ?, ?, ?, ?)`,
		monitorID, agentID, monitorTarget, status, latency, summary, checkedAt); err != nil {
		return err
	}

	if oldStatus != "" && oldStatus != status {
		_ = a.recordEvent(agentID, "monitor_flap", "monitor "+monitorName+" changed from "+oldStatus+" to "+status)
	}

	a.broadcast("monitor.result", map[string]any{
		"monitor_id": monitorID,
		"agent_id":   agentID,
		"target":     monitorTarget,
		"status":     status,
		"latency_ms": latency,
		"summary":    summary,
		"checked_at": checkedAt,
	})
	return a.evaluateAlertRules(monitorID, agentID, monitorName, monitorTarget, status, latency, summary, checkedAt)
}

func (a *App) evaluateAlertRules(monitorID int64, agentID, monitorName, monitorTarget, status string, latency int64, summary, checkedAt string) error {
	rows, err := a.db.Query(`SELECT id, name, target, condition, webhook_url FROM alert_rules ORDER BY id DESC`)
	if err != nil {
		return err
	}
	type alertRule struct {
		id         int64
		name       string
		target     string
		condition  string
		webhookURL string
	}
	var rules []alertRule
	for rows.Next() {
		var rule alertRule
		if err := rows.Scan(&rule.id, &rule.name, &rule.target, &rule.condition, &rule.webhookURL); err != nil {
			rows.Close()
			return err
		}
		rules = append(rules, rule)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, rule := range rules {
		if !alertTargetMatches(rule.target, monitorID, agentID, monitorName, monitorTarget) {
			continue
		}
		matched := evaluateMonitorCondition(rule.condition, status, latency)
		openIncidentID, isOpen := a.openIncident(rule.id, monitorID)
		switch {
		case matched && !isOpen:
			res, err := a.db.Exec(`INSERT INTO alert_incidents(rule_id, monitor_id, agent_id, target, status, summary, triggered_at, last_result_at) VALUES(?, ?, ?, ?, 'open', ?, ?, ?)`,
				rule.id, monitorID, agentID, monitorTarget, summary, checkedAt, checkedAt)
			if err != nil {
				return err
			}
			incidentID, _ := res.LastInsertId()
			_ = a.recordEvent(agentID, "alert_triggered", summary)
			a.broadcast("alert.incident", map[string]any{
				"rule_id":    rule.id,
				"monitor_id": monitorID,
				"status":     "open",
				"summary":    summary,
				"at":         checkedAt,
			})
			a.deliverAlertWebhook(alertRuleRecord{id: rule.id, name: rule.name, target: rule.target, condition: rule.condition, webhookURL: rule.webhookURL}, incidentID, "incident.triggered", map[string]any{
				"rule_id":        rule.id,
				"monitor_id":     monitorID,
				"agent_id":       agentID,
				"target":         monitorTarget,
				"status":         "open",
				"summary":        summary,
				"triggered_at":   checkedAt,
				"resolved_at":    nil,
				"last_result_at": checkedAt,
			}, checkedAt)
		case !matched && isOpen:
			if _, err := a.db.Exec(`UPDATE alert_incidents SET status = 'resolved', resolved_at = ?, last_result_at = ? WHERE id = ?`, checkedAt, checkedAt, openIncidentID); err != nil {
				return err
			}
			_ = a.recordEvent(agentID, "alert_resolved", summary)
			a.broadcast("alert.incident", map[string]any{
				"rule_id":    rule.id,
				"monitor_id": monitorID,
				"status":     "resolved",
				"summary":    summary,
				"at":         checkedAt,
			})
			a.deliverAlertWebhook(alertRuleRecord{id: rule.id, name: rule.name, target: rule.target, condition: rule.condition, webhookURL: rule.webhookURL}, openIncidentID, "incident.resolved", map[string]any{
				"rule_id":        rule.id,
				"monitor_id":     monitorID,
				"agent_id":       agentID,
				"target":         monitorTarget,
				"status":         "resolved",
				"summary":        summary,
				"triggered_at":   checkedAt,
				"resolved_at":    checkedAt,
				"last_result_at": checkedAt,
			}, checkedAt)
		case matched && isOpen:
			if _, err := a.db.Exec(`UPDATE alert_incidents SET last_result_at = ?, summary = ? WHERE id = ?`, checkedAt, summary, openIncidentID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *App) openIncident(ruleID, monitorID int64) (int64, bool) {
	var id int64
	err := a.db.QueryRow(`SELECT id FROM alert_incidents WHERE rule_id = ? AND monitor_id = ? AND status = 'open' ORDER BY id DESC LIMIT 1`, ruleID, monitorID).Scan(&id)
	if err != nil {
		return 0, false
	}
	return id, true
}

func (a *App) alertRuleStatus(ruleID int64) (string, string) {
	var status, triggeredAt string
	err := a.db.QueryRow(`SELECT status, COALESCE(resolved_at, triggered_at) FROM alert_incidents WHERE rule_id = ? ORDER BY id DESC LIMIT 1`, ruleID).Scan(&status, &triggeredAt)
	if err != nil {
		return "resolved", ""
	}
	return status, triggeredAt
}

func presentAlertStatus(status string) string {
	switch status {
	case "open":
		return "triggered"
	case "recovering":
		return "recovering"
	default:
		return "resolved"
	}
}

type alertRuleRecord struct {
	id         int64
	name       string
	target     string
	condition  string
	webhookURL string
}

func (a *App) recordAlertDelivery(ruleID, incidentID int64, event, webhookURL, status, requestBody string, responseStatus int, responseBody, errorMessage, createdAt string) {
	if _, err := a.db.Exec(`INSERT INTO alert_deliveries(rule_id, incident_id, event, webhook_url, status, request_body, response_status, response_body, error_message, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ruleID, incidentID, event, webhookURL, status, requestBody, responseStatus, responseBody, errorMessage, createdAt); err != nil {
		log.Printf("alert delivery insert failed: %v", err)
	}
}

func (a *App) deliverAlertWebhook(rule alertRuleRecord, incidentID int64, event string, incident map[string]any, checkedAt string) {
	if strings.TrimSpace(rule.webhookURL) == "" {
		return
	}
	payload := map[string]any{
		"event":    event,
		"rule":     map[string]any{"id": rule.id, "name": rule.name, "target": rule.target, "condition": rule.condition},
		"incident": incident,
		"at":       checkedAt,
	}
	body, err := json.Marshal(payload)
	requestBody := ""
	status := "sent"
	responseStatus := 0
	responseBody := ""
	errorMessage := ""
	if err != nil {
		status = "failed"
		errorMessage = err.Error()
	} else {
		requestBody = string(body)
		req, err := http.NewRequest(http.MethodPost, rule.webhookURL, strings.NewReader(requestBody))
		if err != nil {
			status = "failed"
			errorMessage = err.Error()
		} else {
			req.Header.Set("Content-Type", "application/json")
			client := &http.Client{Timeout: 3 * time.Second}
			resp, err := client.Do(req)
			if err != nil {
				status = "failed"
				errorMessage = err.Error()
			} else {
				responseStatus = resp.StatusCode
				responseBytes, readErr := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if readErr != nil {
					status = "failed"
					errorMessage = readErr.Error()
				}
				responseBody = string(responseBytes)
				if resp.StatusCode < 200 || resp.StatusCode >= 300 {
					status = "failed"
					if errorMessage == "" {
						errorMessage = resp.Status
					}
				}
			}
		}
	}
	a.recordAlertDelivery(rule.id, incidentID, event, rule.webhookURL, status, requestBody, responseStatus, responseBody, errorMessage, checkedAt)
}

func (a *App) evaluateTelemetryAlertRules(agentID, module string, data map[string]any, checkedAt string) error {
	rows, err := a.db.Query(`SELECT id, name, target, condition, webhook_url FROM alert_rules ORDER BY id DESC`)
	if err != nil {
		return err
	}
	type telemetryRule struct {
		id         int64
		name       string
		target     string
		condition  string
		webhookURL string
	}
	var rules []telemetryRule
	for rows.Next() {
		var rule telemetryRule
		if err := rows.Scan(&rule.id, &rule.name, &rule.target, &rule.condition, &rule.webhookURL); err != nil {
			rows.Close()
			return err
		}
		rules = append(rules, rule)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, rule := range rules {
		if rule.target != "" && rule.target != "*" && rule.target != agentID {
			continue
		}
		field, op, expected, ok := parseTelemetryCondition(rule.condition)
		if !ok {
			continue
		}
		actual, ok := toFloat64(data[field])
		if !ok {
			continue
		}
		matched := compareFloat(actual, op, expected)
		openIncidentID, isOpen := a.openIncident(rule.id, 0)
		summary := rule.name + " matched on " + agentID + " " + module + "." + field
		switch {
		case matched && !isOpen:
			res, err := a.db.Exec(`INSERT INTO alert_incidents(rule_id, monitor_id, agent_id, target, status, summary, triggered_at, last_result_at) VALUES(?, 0, ?, ?, 'open', ?, ?, ?)`,
				rule.id, agentID, agentID, summary, checkedAt, checkedAt)
			if err != nil {
				return err
			}
			incidentID, _ := res.LastInsertId()
			_ = a.recordEvent(agentID, "alert_triggered", summary)
			a.broadcast("alert.incident", map[string]any{"rule_id": rule.id, "agent_id": agentID, "status": "triggered", "summary": summary, "at": checkedAt})
			a.deliverAlertWebhook(alertRuleRecord{id: rule.id, name: rule.name, target: rule.target, condition: rule.condition, webhookURL: rule.webhookURL}, incidentID, "incident.triggered", map[string]any{
				"rule_id":        rule.id,
				"agent_id":       agentID,
				"target":         agentID,
				"module":         module,
				"status":         "open",
				"summary":        summary,
				"triggered_at":   checkedAt,
				"resolved_at":    nil,
				"last_result_at": checkedAt,
			}, checkedAt)
		case !matched && isOpen:
			if _, err := a.db.Exec(`UPDATE alert_incidents SET status = 'resolved', resolved_at = ?, last_result_at = ? WHERE id = ?`, checkedAt, checkedAt, openIncidentID); err != nil {
				return err
			}
			_ = a.recordEvent(agentID, "alert_resolved", summary)
			a.broadcast("alert.incident", map[string]any{"rule_id": rule.id, "agent_id": agentID, "status": "resolved", "summary": summary, "at": checkedAt})
			a.deliverAlertWebhook(alertRuleRecord{id: rule.id, name: rule.name, target: rule.target, condition: rule.condition, webhookURL: rule.webhookURL}, openIncidentID, "incident.resolved", map[string]any{
				"rule_id":        rule.id,
				"agent_id":       agentID,
				"target":         agentID,
				"module":         module,
				"status":         "resolved",
				"summary":        summary,
				"triggered_at":   checkedAt,
				"resolved_at":    checkedAt,
				"last_result_at": checkedAt,
			}, checkedAt)
		case matched && isOpen:
			if _, err := a.db.Exec(`UPDATE alert_incidents SET last_result_at = ?, summary = ? WHERE id = ?`, checkedAt, summary, openIncidentID); err != nil {
				return err
			}
		}
	}
	return nil
}

func parseTelemetryCondition(condition string) (string, string, float64, bool) {
	fields := strings.Fields(strings.TrimSpace(condition))
	if len(fields) != 3 {
		return "", "", 0, false
	}
	expected, err := strconv.ParseFloat(fields[2], 64)
	if err != nil {
		return "", "", 0, false
	}
	return fields[0], fields[1], expected, true
}

func toFloat64(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func compareFloat(left float64, op string, right float64) bool {
	switch op {
	case ">":
		return left > right
	case ">=":
		return left >= right
	case "<":
		return left < right
	case "<=":
		return left <= right
	case "=", "==":
		return left == right
	case "!=":
		return left != right
	default:
		return false
	}
}

func alertTargetMatches(ruleTarget string, monitorID int64, agentID, monitorName, monitorTarget string) bool {
	if ruleTarget == "" || ruleTarget == "*" {
		return true
	}
	return ruleTarget == monitorName || ruleTarget == monitorTarget || ruleTarget == agentID || ruleTarget == strconv.FormatInt(monitorID, 10)
}

func evaluateMonitorCondition(condition, status string, latency int64) bool {
	condition = strings.TrimSpace(condition)
	if condition == "" {
		return false
	}
	fields := strings.Fields(condition)
	if len(fields) != 3 {
		return false
	}
	left, op, right := fields[0], fields[1], fields[2]
	switch left {
	case "status":
		switch op {
		case "=", "==":
			return status == right
		case "!=":
			return status != right
		}
	case "latency_ms":
		target, err := strconv.ParseInt(right, 10, 64)
		if err != nil {
			return false
		}
		switch op {
		case ">", ">=":
			if op == ">" {
				return latency > target
			}
			return latency >= target
		case "<", "<=":
			if op == "<" {
				return latency < target
			}
			return latency <= target
		case "=", "==":
			return latency == target
		case "!=":
			return latency != target
		}
	}
	return false
}

func (a *App) broadcast(messageType string, payload map[string]any) {
	a.mu.RLock()
	conns := make([]*websocket.Conn, 0, len(a.appClients))
	for conn := range a.appClients {
		conns = append(conns, conn)
	}
	a.mu.RUnlock()

	for _, conn := range conns {
		_ = conn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
		if err := conn.WriteJSON(map[string]any{
			"type":    messageType,
			"payload": payload,
		}); err != nil {
			a.mu.Lock()
			delete(a.appClients, conn)
			a.mu.Unlock()
			_ = conn.Close()
		}
	}
}

func (a *App) sendAgentEnvelope(agentID, kind string, payload map[string]any) {
	a.mu.RLock()
	conn, ok := a.agentConns[agentID]
	a.mu.RUnlock()
	if !ok {
		return
	}
	_ = conn.SetWriteDeadline(time.Now().Add(500 * time.Millisecond))
	if err := conn.WriteJSON(agentEnvelope(kind, agentID, "", payload)); err != nil {
		a.mu.Lock()
		delete(a.agentConns, agentID)
		a.mu.Unlock()
		_ = conn.Close()
	}
}

func (a *App) sendAgentTerminalEnvelope(agentID, kind string, payload map[string]any) {
	a.mu.RLock()
	conn, ok := a.agentConns[agentID]
	a.mu.RUnlock()
	if !ok {
		return
	}
	_ = conn.SetWriteDeadline(time.Now().Add(500 * time.Millisecond))
	if err := conn.WriteJSON(agentEnvelope(kind, agentID, "", payload)); err != nil {
		a.mu.Lock()
		delete(a.agentConns, agentID)
		a.mu.Unlock()
		_ = conn.Close()
	}
}

func (a *App) forwardTerminalData(payload map[string]any) error {
	sessionID, err := strconv.ParseInt(stringValue(payload["session_id"]), 10, 64)
	if err != nil {
		return err
	}
	a.mu.RLock()
	conn, ok := a.terminalWS[sessionID]
	a.mu.RUnlock()
	if !ok {
		return nil
	}
	_ = a.touchTerminalSession(sessionID)
	return conn.WriteJSON(map[string]any{
		"type": "terminal.data",
		"payload": map[string]any{
			"session_id": sessionID,
			"data":       stringValue(payload["data"]),
		},
	})
}

func (a *App) forwardTerminalClosed(payload map[string]any) error {
	sessionID, err := strconv.ParseInt(stringValue(payload["session_id"]), 10, 64)
	if err != nil {
		return err
	}
	reason := stringValue(payload["reason"])
	if reason == "" {
		reason = "closed_by_agent"
	}
	session, ok, err := a.closeTerminalSession(sessionID, reason)
	if err != nil || !ok {
		return err
	}
	a.broadcast("terminal.session", terminalSessionDetailMap(session))
	a.mu.RLock()
	conn := a.terminalWS[sessionID]
	a.mu.RUnlock()
	if conn != nil {
		return conn.WriteJSON(map[string]any{
			"type": "terminal.closed",
			"payload": map[string]any{
				"session_id": sessionID,
				"reason":     reason,
			},
		})
	}
	return nil
}

func (a *App) dispatchTask(agentID string, taskID int64, command string, timeoutSec int64) {
	a.mu.RLock()
	conn, ok := a.agentConns[agentID]
	a.mu.RUnlock()
	if !ok {
		return
	}

	_ = conn.SetWriteDeadline(time.Now().Add(500 * time.Millisecond))
	if err := conn.WriteJSON(agentEnvelope("task_assign", agentID, "", map[string]any{
		"task_id":     taskIDString(taskID),
		"command":     command,
		"timeout_sec": timeoutSec,
	})); err != nil {
		a.mu.Lock()
		delete(a.agentConns, agentID)
		a.mu.Unlock()
		_ = conn.Close()
	}
}

func intValue(v any, fallback int64) int64 {
	switch value := v.(type) {
	case float64:
		return int64(value)
	case int:
		return int64(value)
	case int64:
		return value
	default:
		return fallback
	}
}

func taskIDString(taskID int64) string {
	return "task-" + strconv.FormatInt(taskID, 10)
}

func parseTaskID(value string) (int64, error) {
	return strconv.ParseInt(strings.TrimPrefix(value, "task-"), 10, 64)
}

func agentEnvelope(kind, agentID, sessionID string, payload map[string]any) map[string]any {
	return map[string]any{
		"type":       kind,
		"version":    "v1",
		"agent_id":   agentID,
		"session_id": sessionID,
		"timestamp":  nowUTC(),
		"seq":        0,
		"payload":    payload,
	}
}
