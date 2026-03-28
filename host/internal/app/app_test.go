package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestLoginAndMe(t *testing.T) {
	app := newTestApp(t)
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	body, _ := json.Marshal(map[string]string{"username": "admin", "password": "admin123!"})
	res, err := http.Post(server.URL+"/api/auth/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("login request failed: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", res.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/auth/me", nil)
	req.AddCookie(res.Cookies()[0])
	meRes, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("me request failed: %v", err)
	}
	defer meRes.Body.Close()
	var payload map[string]any
	if err := json.NewDecoder(meRes.Body).Decode(&payload); err != nil {
		t.Fatalf("decode me response: %v", err)
	}
	if payload["username"] != "admin" {
		t.Fatalf("expected username admin, got %#v", payload["username"])
	}
}

func TestLogoutAndUsers(t *testing.T) {
	app := newTestApp(t)
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	client := authedClient(t, server.URL)

	req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/users", nil)
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("users request failed: %v", err)
	}
	defer res.Body.Close()
	var users []map[string]any
	if err := json.NewDecoder(res.Body).Decode(&users); err != nil {
		t.Fatalf("decode users: %v", err)
	}
	if len(users) != 1 || users[0]["role"] != "admin" {
		t.Fatalf("expected seeded admin user, got %#v", users)
	}

	logoutReq, _ := http.NewRequest(http.MethodPost, server.URL+"/api/auth/logout", nil)
	logoutRes, err := client.Do(logoutReq)
	if err != nil {
		t.Fatalf("logout request failed: %v", err)
	}
	defer logoutRes.Body.Close()
	if logoutRes.StatusCode != http.StatusOK {
		t.Fatalf("expected logout 200, got %d", logoutRes.StatusCode)
	}

	meReq, _ := http.NewRequest(http.MethodGet, server.URL+"/api/auth/me", nil)
	meRes, err := client.Do(meReq)
	if err != nil {
		t.Fatalf("me after logout failed: %v", err)
	}
	defer meRes.Body.Close()
	if meRes.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected me after logout to be unauthorized, got %d", meRes.StatusCode)
	}
}

func TestSettingsSummaryIncludesCounts(t *testing.T) {
	app := newTestApp(t)
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	client := authedClient(t, server.URL)
	_ = postJSON(t, client, server.URL+"/api/tasks", map[string]any{
		"name":        "Nightly cache warm",
		"agent_id":    "agent-001",
		"command":     "whoami",
		"schedule":    "every:5m",
		"timeout_sec": 20,
	})
	_ = postJSON(t, client, server.URL+"/api/tasks", map[string]any{
		"name":        "Manual check",
		"agent_id":    "agent-001",
		"command":     "uptime",
		"schedule":    "",
		"timeout_sec": 20,
	})
	_ = postJSON(t, client, server.URL+"/api/monitors", map[string]any{
		"name":      "Homepage",
		"type":      "http",
		"target":    "https://example.com",
		"schedule":  "every:5m",
		"agent_id":  "agent-001",
		"threshold": 2000,
	})

	req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/settings", nil)
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("settings request failed: %v", err)
	}
	defer res.Body.Close()
	var settings map[string]any
	if err := json.NewDecoder(res.Body).Decode(&settings); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	if settings["userCount"] != float64(1) {
		t.Fatalf("expected one user, got %#v", settings["userCount"])
	}
	scheduler, ok := settings["scheduler"].(map[string]any)
	if !ok {
		t.Fatalf("expected scheduler object, got %#v", settings["scheduler"])
	}
	taskScheduler, ok := scheduler["task"].(map[string]any)
	if !ok {
		t.Fatalf("expected task scheduler object, got %#v", scheduler["task"])
	}
	if taskScheduler["scheduledCount"] != float64(1) {
		t.Fatalf("expected one scheduled task, got %#v", taskScheduler["scheduledCount"])
	}
	if taskScheduler["manualCount"] != float64(1) {
		t.Fatalf("expected one manual task, got %#v", taskScheduler["manualCount"])
	}
}

func TestAgentLifecycleAndDashboard(t *testing.T) {
	app := newTestApp(t)
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	wsURL := "ws" + server.URL[len("http"):] + "/ws/agent"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial agent websocket: %v", err)
	}
	defer conn.Close()

	messages := []Envelope{
		{Type: "hello", Version: "v1", AgentID: "agent-001", SessionID: "sess-001", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 1, Payload: map[string]any{"hostname": "edge-a", "platform": "darwin", "arch": "arm64"}},
		{Type: "auth", Version: "v1", AgentID: "agent-001", SessionID: "sess-001", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 2, Payload: map[string]any{"token": "agent-secret"}},
		{Type: "capabilities", Version: "v1", AgentID: "agent-001", SessionID: "sess-001", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 3, Payload: map[string]any{"modules": []map[string]any{{"name": "host_info", "version": "1.0.0", "enabled": true}, {"name": "system_health", "version": "1.0.0", "enabled": true}}}},
		{Type: "telemetry", Version: "v1", AgentID: "agent-001", SessionID: "sess-001", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 4, Payload: map[string]any{"module": "system_health", "data": map[string]any{"cpu_percent": 12.5, "mem_percent": 53.1, "disk_percent": 71.2}}},
		{Type: "heartbeat", Version: "v1", AgentID: "agent-001", SessionID: "sess-001", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 5, Payload: map[string]any{}},
	}
	for _, msg := range messages {
		if err := conn.WriteJSON(msg); err != nil {
			t.Fatalf("write websocket message: %v", err)
		}
	}

	req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/dashboard", nil)
	req.Header.Set("X-Debug-Admin", "1")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("dashboard request failed: %v", err)
	}
	defer res.Body.Close()
	var dashboard map[string]any
	if err := json.NewDecoder(res.Body).Decode(&dashboard); err != nil {
		t.Fatalf("decode dashboard: %v", err)
	}
	if dashboard["agentCount"].(float64) != 1 {
		t.Fatalf("expected one agent, got %#v", dashboard["agentCount"])
	}

	agentReq, _ := http.NewRequest(http.MethodGet, server.URL+"/api/agents/agent-001", nil)
	agentReq.Header.Set("X-Debug-Admin", "1")
	agentRes, err := http.DefaultClient.Do(agentReq)
	if err != nil {
		t.Fatalf("agent detail request failed: %v", err)
	}
	defer agentRes.Body.Close()
	var detail struct {
		ID      string         `json:"id"`
		Status  string         `json:"status"`
		Metrics map[string]any `json:"metrics"`
	}
	if err := json.NewDecoder(agentRes.Body).Decode(&detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail.Status != "online" {
		t.Fatalf("expected online status, got %s", detail.Status)
	}
	if _, ok := detail.Metrics["system_health"]; !ok {
		t.Fatalf("expected system_health metrics, got %#v", detail.Metrics)
	}
}

func TestMonitorAndTaskCRUD(t *testing.T) {
	app := newTestApp(t)
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	client := authedClient(t, server.URL)
	monitor := postJSON(t, client, server.URL+"/api/monitors", map[string]any{"name": "Homepage", "type": "http", "target": "https://example.com", "schedule": "*/5 * * * *", "agent_id": "agent-001", "threshold": 2000})
	if monitor["name"] != "Homepage" {
		t.Fatalf("expected monitor name Homepage, got %#v", monitor["name"])
	}
	monitorID := int64(monitor["id"].(float64))
	res, err := client.Get(server.URL + "/api/monitors/" + strconv.FormatInt(monitorID, 10) + "/results")
	if err != nil {
		t.Fatalf("get monitor results failed: %v", err)
	}
	defer res.Body.Close()
	var monitorResults []map[string]any
	if err := json.NewDecoder(res.Body).Decode(&monitorResults); err != nil {
		t.Fatalf("decode monitor results: %v", err)
	}
	if len(monitorResults) == 0 {
		t.Fatalf("expected at least one monitor result")
	}
	task := postJSON(t, client, server.URL+"/api/tasks", map[string]any{"name": "Disk usage", "agent_id": "agent-001", "command": "df -h", "schedule": "", "timeout_sec": 30})
	if task["name"] != "Disk usage" {
		t.Fatalf("expected task name, got %#v", task["name"])
	}
	req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/tasks", nil)
	taskRes, err := client.Do(req)
	if err != nil {
		t.Fatalf("list tasks failed: %v", err)
	}
	defer taskRes.Body.Close()
	var list []map[string]any
	if err := json.NewDecoder(taskRes.Body).Decode(&list); err != nil {
		t.Fatalf("decode tasks: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("expected one task, got %d", len(list))
	}
}

func TestAppWebsocketBroadcastsAgentEvents(t *testing.T) {
	app := newTestApp(t)
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	client := authedClient(t, server.URL)
	_ = client

	wsURL := "ws" + server.URL[len("http"):] + "/ws/app"
	header := http.Header{}
	loginReq, _ := http.NewRequest(http.MethodGet, server.URL+"/api/auth/me", nil)
	for _, cookie := range client.Jar.Cookies(loginReq.URL) {
		header.Add("Cookie", cookie.String())
	}

	appConn, _, err := websocket.DefaultDialer.Dial(wsURL, header)
	if err != nil {
		t.Fatalf("dial app websocket: %v", err)
	}
	defer appConn.Close()

	agentConn, _, err := websocket.DefaultDialer.Dial("ws"+server.URL[len("http"):]+"/ws/agent", nil)
	if err != nil {
		t.Fatalf("dial agent websocket: %v", err)
	}
	defer agentConn.Close()

	frames := []Envelope{
		{Type: "hello", Version: "v1", AgentID: "agent-rt", SessionID: "sess-rt", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 1, Payload: map[string]any{"hostname": "edge-rt", "platform": "linux", "arch": "amd64"}},
		{Type: "auth", Version: "v1", AgentID: "agent-rt", SessionID: "sess-rt", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 2, Payload: map[string]any{"token": "agent-secret"}},
		{Type: "telemetry", Version: "v1", AgentID: "agent-rt", SessionID: "sess-rt", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 3, Payload: map[string]any{"module": "system_health", "data": map[string]any{"cpu_percent": 31.4, "mem_percent": 66.2, "disk_percent": 40.0}}},
	}
	for _, frame := range frames {
		if err := agentConn.WriteJSON(frame); err != nil {
			t.Fatalf("write frame: %v", err)
		}
	}

	_ = appConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var message map[string]any
	for {
		if err := appConn.ReadJSON(&message); err != nil {
			t.Fatalf("read app websocket: %v", err)
		}
		if message["type"] == "agent.update" {
			payload, ok := message["payload"].(map[string]any)
			if !ok {
				t.Fatalf("expected payload object, got %#v", message["payload"])
			}
			if payload["agent_id"] != "agent-rt" {
				t.Fatalf("expected agent-rt, got %#v", payload["agent_id"])
			}
			break
		}
	}
}

func TestCreatingTaskDispatchesToOnlineAgent(t *testing.T) {
	app := newTestApp(t)
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	agentConn, _, err := websocket.DefaultDialer.Dial("ws"+server.URL[len("http"):]+"/ws/agent", nil)
	if err != nil {
		t.Fatalf("dial agent websocket: %v", err)
	}
	defer agentConn.Close()

	hello := Envelope{Type: "hello", Version: "v1", AgentID: "agent-dispatch", SessionID: "sess-dispatch", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 1, Payload: map[string]any{"hostname": "dispatch-node", "platform": "linux", "arch": "amd64"}}
	auth := Envelope{Type: "auth", Version: "v1", AgentID: "agent-dispatch", SessionID: "sess-dispatch", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 2, Payload: map[string]any{"token": "agent-secret"}}
	if err := agentConn.WriteJSON(hello); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	if err := agentConn.WriteJSON(auth); err != nil {
		t.Fatalf("write auth: %v", err)
	}

	var authReply map[string]any
	if err := agentConn.ReadJSON(&authReply); err != nil {
		t.Fatalf("read auth reply: %v", err)
	}

	client := authedClient(t, server.URL)
	task := postJSON(t, client, server.URL+"/api/tasks", map[string]any{
		"name":        "Uptime",
		"agent_id":    "agent-dispatch",
		"command":     "uptime",
		"schedule":    "",
		"timeout_sec": 15,
	})
	if task["name"] != "Uptime" {
		t.Fatalf("expected task to be created, got %#v", task)
	}
	taskID := int64(task["id"].(float64))

	_ = agentConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var dispatch map[string]any
	if err := agentConn.ReadJSON(&dispatch); err != nil {
		t.Fatalf("read task dispatch: %v", err)
	}
	if dispatch["type"] != "task_assign" {
		t.Fatalf("expected task_assign, got %#v", dispatch["type"])
	}
	payload, ok := dispatch["payload"].(map[string]any)
	if !ok {
		t.Fatalf("expected dispatch payload, got %#v", dispatch["payload"])
	}
	if payload["command"] != "uptime" {
		t.Fatalf("expected uptime command, got %#v", payload["command"])
	}

	taskAssignID := payload["task_id"].(string)
	result := Envelope{
		Type:      "task_result",
		Version:   "v1",
		AgentID:   "agent-dispatch",
		SessionID: "sess-dispatch",
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Seq:       3,
		Payload: map[string]any{
			"task_id": taskAssignID,
			"status":  "success",
			"output":  "up 10 days",
		},
	}
	if err := agentConn.WriteJSON(result); err != nil {
		t.Fatalf("write task result: %v", err)
	}

	assertEventually(t, 2*time.Second, func() bool {
		var count int
		if err := app.db.QueryRow(`SELECT COUNT(*) FROM task_runs WHERE task_id = ?`, taskID).Scan(&count); err != nil {
			return false
		}
		return count == 1
	}, "single task run row after writeback")

	var list []map[string]any
	deadline := time.Now().Add(2 * time.Second)
	for {
		req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/tasks", nil)
		res, err := client.Do(req)
		if err != nil {
			t.Fatalf("list tasks after result: %v", err)
		}
		if err := json.NewDecoder(res.Body).Decode(&list); err != nil {
			res.Body.Close()
			t.Fatalf("decode task list after result: %v", err)
		}
		res.Body.Close()
		if len(list) > 0 {
			lastRun := list[0]["lastRun"].(map[string]any)
			if lastRun["status"] == "success" && lastRun["output"] == "up 10 days" {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected successful run, got %#v", list)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestAlertRuleCRUD(t *testing.T) {
	app := newTestApp(t)
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	client := authedClient(t, server.URL)
	alert := postJSON(t, client, server.URL+"/api/alerts", map[string]any{
		"name":      "CPU high",
		"target":    "agent-001",
		"condition": "cpu_percent > 80",
		"channels":  []string{"webhook"},
	})
	if alert["name"] != "CPU high" {
		t.Fatalf("expected alert rule to be created, got %#v", alert)
	}

	req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/alerts", nil)
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("list alerts failed: %v", err)
	}
	defer res.Body.Close()
	var list []map[string]any
	if err := json.NewDecoder(res.Body).Decode(&list); err != nil {
		t.Fatalf("decode alert list: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("expected one alert rule, got %d", len(list))
	}
	if list[0]["condition"] != "cpu_percent > 80" {
		t.Fatalf("unexpected alert condition: %#v", list[0]["condition"])
	}
}

func TestMonitorResultsAndAlertIncidents(t *testing.T) {
	app := newTestApp(t)
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	client := authedClient(t, server.URL)
	monitor := postJSON(t, client, server.URL+"/api/monitors", map[string]any{
		"name":      "Homepage",
		"type":      "http",
		"target":    "https://example.com",
		"schedule":  "*/5 * * * *",
		"agent_id":  "agent-001",
		"threshold": 2000,
	})
	monitorID := int64(monitor["id"].(float64))

	_ = postJSON(t, client, server.URL+"/api/alerts", map[string]any{
		"name":      "Homepage latency",
		"target":    "Homepage",
		"condition": "latency_ms > 2000",
		"channels":  []string{"webhook"},
	})

	result := postJSON(t, client, server.URL+"/api/monitors/"+jsonNumberString(monitorID)+"/results", map[string]any{
		"status":     "warning",
		"latency_ms": 2500,
		"summary":    "probe exceeded threshold",
	})
	if result["status"] != "warning" {
		t.Fatalf("expected warning result, got %#v", result["status"])
	}

	req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/monitors/"+jsonNumberString(monitorID)+"/results", nil)
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("list monitor results failed: %v", err)
	}
	defer res.Body.Close()
	var results []map[string]any
	if err := json.NewDecoder(res.Body).Decode(&results); err != nil {
		t.Fatalf("decode monitor results: %v", err)
	}
	if len(results) < 2 {
		t.Fatalf("expected monitor history to contain initial and posted results, got %d", len(results))
	}
	if results[0]["latencyMs"] != float64(2500) {
		t.Fatalf("expected latest latency 2500, got %#v", results[0]["latencyMs"])
	}

	incidentReq, _ := http.NewRequest(http.MethodGet, server.URL+"/api/alerts/incidents", nil)
	incidentRes, err := client.Do(incidentReq)
	if err != nil {
		t.Fatalf("list incidents failed: %v", err)
	}
	defer incidentRes.Body.Close()
	var incidents []map[string]any
	if err := json.NewDecoder(incidentRes.Body).Decode(&incidents); err != nil {
		t.Fatalf("decode incidents: %v", err)
	}
	if len(incidents) != 1 {
		t.Fatalf("expected one incident, got %d", len(incidents))
	}
	if incidents[0]["status"] != "open" {
		t.Fatalf("expected open incident, got %#v", incidents[0]["status"])
	}
}

func TestMonitorSchedulerRunsInBackground(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer target.Close()

	app := newTestApp(t)
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	client := authedClient(t, server.URL)
	monitor := postJSON(t, client, server.URL+"/api/monitors", map[string]any{
		"name":      "SchedulerProbe",
		"type":      "http",
		"target":    target.URL,
		"schedule":  "every:1s",
		"agent_id":  "agent-001",
		"threshold": 5000,
	})
	monitorID := int64(monitor["id"].(float64))

	assertEventually(t, 20*time.Second, func() bool {
		var count int
		if err := app.db.QueryRow(`SELECT COUNT(*) FROM monitor_results_history WHERE monitor_id = ?`, monitorID).Scan(&count); err != nil {
			return false
		}
		return count >= 2
	}, "background scheduler to append monitor history")
}

func TestTaskSchedulerDispatchesScheduledTask(t *testing.T) {
	app := newTestApp(t)
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	agentConn, _, err := websocket.DefaultDialer.Dial("ws"+server.URL[len("http"):]+"/ws/agent", nil)
	if err != nil {
		t.Fatalf("dial scheduled agent websocket: %v", err)
	}
	defer agentConn.Close()
	if err := agentConn.WriteJSON(Envelope{Type: "hello", Version: "v1", AgentID: "agent-sched", SessionID: "sess-sched", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 1, Payload: map[string]any{"hostname": "sched-node", "platform": "linux", "arch": "amd64"}}); err != nil {
		t.Fatalf("write scheduled hello: %v", err)
	}
	if err := agentConn.WriteJSON(Envelope{Type: "auth", Version: "v1", AgentID: "agent-sched", SessionID: "sess-sched", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 2, Payload: map[string]any{"token": "agent-secret"}}); err != nil {
		t.Fatalf("write scheduled auth: %v", err)
	}
	var authReply map[string]any
	if err := agentConn.ReadJSON(&authReply); err != nil {
		t.Fatalf("read scheduled auth reply: %v", err)
	}

	client := authedClient(t, server.URL)
	task := postJSON(t, client, server.URL+"/api/tasks", map[string]any{
		"name":        "Scheduled whoami",
		"agent_id":    "agent-sched",
		"command":     "whoami",
		"schedule":    "every:5m",
		"timeout_sec": 15,
	})
	taskID := int64(task["id"].(float64))
	app.runTaskScheduler()

	_ = agentConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var dispatch map[string]any
	if err := agentConn.ReadJSON(&dispatch); err != nil {
		t.Fatalf("read scheduled task dispatch: %v", err)
	}
	if dispatch["type"] != "task_assign" {
		t.Fatalf("expected task_assign, got %#v", dispatch["type"])
	}
	payload, ok := dispatch["payload"].(map[string]any)
	if !ok {
		t.Fatalf("expected scheduled dispatch payload, got %#v", dispatch["payload"])
	}
	taskAssignID := payload["task_id"].(string)
	if taskAssignID == "" {
		t.Fatalf("expected task id in scheduled dispatch")
	}

	if err := agentConn.WriteJSON(Envelope{
		Type:      "task_result",
		Version:   "v1",
		AgentID:   "agent-sched",
		SessionID: "sess-sched",
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Seq:       3,
		Payload: map[string]any{
			"task_id": taskAssignID,
			"status":  "success",
			"output":  "lemonawa",
		},
	}); err != nil {
		t.Fatalf("write scheduled task result: %v", err)
	}

	assertEventually(t, 2*time.Second, func() bool {
		var count int
		if err := app.db.QueryRow(`SELECT COUNT(*) FROM task_runs WHERE task_id = ? AND status = 'success'`, taskID).Scan(&count); err != nil {
			return false
		}
		return count == 1
	}, "scheduled task writeback to success")
}

func TestTaskSchedulerSkipsManualAndInvalidSchedules(t *testing.T) {
	app := newTestApp(t)
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	client := authedClient(t, server.URL)
	manual := postJSON(t, client, server.URL+"/api/tasks", map[string]any{
		"name":        "Manual",
		"agent_id":    "agent-sched",
		"command":     "whoami",
		"schedule":    "",
		"timeout_sec": 15,
	})
	invalid := postJSON(t, client, server.URL+"/api/tasks", map[string]any{
		"name":        "Invalid",
		"agent_id":    "agent-sched",
		"command":     "whoami",
		"schedule":    "nope",
		"timeout_sec": 15,
	})
	valid := postJSON(t, client, server.URL+"/api/tasks", map[string]any{
		"name":        "Valid",
		"agent_id":    "agent-sched",
		"command":     "whoami",
		"schedule":    "every:5m",
		"timeout_sec": 15,
	})

	manualID := int64(manual["id"].(float64))
	invalidID := int64(invalid["id"].(float64))
	validID := int64(valid["id"].(float64))

	app.runTaskScheduler()

	var manualScheduledRuns, invalidScheduledRuns, validScheduledRuns int
	if err := app.db.QueryRow(`SELECT COUNT(*) FROM task_runs WHERE task_id = ?`, manualID).Scan(&manualScheduledRuns); err != nil {
		t.Fatalf("manual task run count failed: %v", err)
	}
	if err := app.db.QueryRow(`SELECT COUNT(*) FROM task_runs WHERE task_id = ?`, invalidID).Scan(&invalidScheduledRuns); err != nil {
		t.Fatalf("invalid task run count failed: %v", err)
	}
	if err := app.db.QueryRow(`SELECT COUNT(*) FROM task_runs WHERE task_id = ?`, validID).Scan(&validScheduledRuns); err != nil {
		t.Fatalf("valid task run count failed: %v", err)
	}
	if manualScheduledRuns != 1 {
		t.Fatalf("expected manual task to stay with one seeded run, got %d rows", manualScheduledRuns)
	}
	if invalidScheduledRuns != 0 {
		t.Fatalf("expected invalid schedule to stay without runs, got %d rows", invalidScheduledRuns)
	}
	if validScheduledRuns != 1 {
		t.Fatalf("expected one scheduled run, got %d", validScheduledRuns)
	}

	var status string
	if err := app.db.QueryRow(`SELECT status FROM task_runs WHERE task_id = ? ORDER BY id DESC LIMIT 1`, validID).Scan(&status); err != nil {
		t.Fatalf("valid task latest status failed: %v", err)
	}
	if status != "scheduled" {
		t.Fatalf("expected latest valid task row to be scheduled, got %s", status)
	}

	app.runTaskScheduler()
	if err := app.db.QueryRow(`SELECT COUNT(*) FROM task_runs WHERE task_id = ?`, validID).Scan(&validScheduledRuns); err != nil {
		t.Fatalf("valid task recount failed: %v", err)
	}
	if validScheduledRuns != 1 {
		t.Fatalf("expected scheduler to avoid duplicate dispatch, got %d", validScheduledRuns)
	}
}

func TestTelemetryAlertLifecycle(t *testing.T) {
	app := newTestApp(t)
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	client := authedClient(t, server.URL)
	_ = postJSON(t, client, server.URL+"/api/alerts", map[string]any{
		"name":      "CPU high",
		"target":    "agent-telemetry",
		"condition": "cpu_percent > 80",
		"channels":  []string{"webhook"},
	})

	agentConn, _, err := websocket.DefaultDialer.Dial("ws"+server.URL[len("http"):]+"/ws/agent", nil)
	if err != nil {
		t.Fatalf("dial agent websocket: %v", err)
	}
	defer agentConn.Close()

	frames := []Envelope{
		{Type: "hello", Version: "v1", AgentID: "agent-telemetry", SessionID: "sess-telemetry", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 1, Payload: map[string]any{"hostname": "edge-telemetry", "platform": "linux", "arch": "amd64"}},
		{Type: "auth", Version: "v1", AgentID: "agent-telemetry", SessionID: "sess-telemetry", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 2, Payload: map[string]any{"token": "agent-secret"}},
		{Type: "telemetry", Version: "v1", AgentID: "agent-telemetry", SessionID: "sess-telemetry", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 3, Payload: map[string]any{"module": "system_health", "data": map[string]any{"cpu_percent": 92.0}}},
		{Type: "telemetry", Version: "v1", AgentID: "agent-telemetry", SessionID: "sess-telemetry", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 4, Payload: map[string]any{"module": "system_health", "data": map[string]any{"cpu_percent": 18.0}}},
	}
	for _, frame := range frames {
		if err := agentConn.WriteJSON(frame); err != nil {
			t.Fatalf("write telemetry frame: %v", err)
		}
	}

	assertEventually(t, 2*time.Second, func() bool {
		req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/alerts", nil)
		res, err := client.Do(req)
		if err != nil {
			return false
		}
		defer res.Body.Close()
		var alerts []map[string]any
		if err := json.NewDecoder(res.Body).Decode(&alerts); err != nil || len(alerts) != 1 {
			return false
		}
		return alerts[0]["status"] == "resolved"
	}, "telemetry alert to resolve")

	assertEventually(t, 2*time.Second, func() bool {
		var count int
		var status string
		if err := app.db.QueryRow(`SELECT COUNT(*), COALESCE(MAX(status), '') FROM alert_incidents WHERE agent_id = ?`, "agent-telemetry").Scan(&count, &status); err != nil {
			return false
		}
		return count == 1 && status == "resolved"
	}, "telemetry incident to resolve")
}

func TestMonitorResultsTriggerAlertIncidents(t *testing.T) {
	app := newTestApp(t)
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	client := authedClient(t, server.URL)
	monitor := postJSON(t, client, server.URL+"/api/monitors", map[string]any{
		"name":      "Homepage",
		"type":      "http",
		"target":    "https://example.com",
		"schedule":  "*/5 * * * *",
		"agent_id":  "agent-001",
		"threshold": 2000,
	})
	monitorID := int64(monitor["id"].(float64))

	alert := postJSON(t, client, server.URL+"/api/alerts", map[string]any{
		"name":      "Homepage slow",
		"target":    "Homepage",
		"condition": "latency_ms > 100",
		"channels":  []string{"webhook"},
	})
	if alert["name"] != "Homepage slow" {
		t.Fatalf("expected alert rule to be created, got %#v", alert)
	}

	_ = postJSON(t, client, server.URL+"/api/monitors/"+strconv.FormatInt(monitorID, 10)+"/results", map[string]any{
		"status":     "unhealthy",
		"latency_ms": 250,
		"summary":    "slow response",
	})

	req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/alerts/incidents", nil)
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("list incidents failed: %v", err)
	}
	defer res.Body.Close()
	var incidents []map[string]any
	if err := json.NewDecoder(res.Body).Decode(&incidents); err != nil {
		t.Fatalf("decode incidents: %v", err)
	}
	if len(incidents) != 1 {
		t.Fatalf("expected one open incident, got %d", len(incidents))
	}
	if incidents[0]["status"] != "open" {
		t.Fatalf("expected open incident, got %#v", incidents[0]["status"])
	}

	_ = postJSON(t, client, server.URL+"/api/monitors/"+strconv.FormatInt(monitorID, 10)+"/results", map[string]any{
		"status":     "healthy",
		"latency_ms": 40,
		"summary":    "recovered",
	})

	res, err = client.Do(req)
	if err != nil {
		t.Fatalf("list incidents after recovery failed: %v", err)
	}
	defer res.Body.Close()
	incidents = nil
	if err := json.NewDecoder(res.Body).Decode(&incidents); err != nil {
		t.Fatalf("decode incidents after recovery: %v", err)
	}
	if len(incidents) != 1 {
		t.Fatalf("expected one incident record after recovery, got %d", len(incidents))
	}
	if incidents[0]["status"] != "resolved" {
		t.Fatalf("expected resolved incident, got %#v", incidents[0]["status"])
	}
}

func TestAlertWebhookDeliveryAndPersistence(t *testing.T) {
	app := newTestApp(t)
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	deliveries := make(chan map[string]any, 2)
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		deliveries <- payload
		w.WriteHeader(http.StatusNoContent)
	}))
	defer webhook.Close()

	client := authedClient(t, server.URL)
	alert := postJSON(t, client, server.URL+"/api/alerts", map[string]any{
		"name":        "Homepage slow",
		"target":      "Homepage",
		"condition":   "latency_ms > 100",
		"channels":    []string{"webhook"},
		"webhook_url": webhook.URL,
	})
	if alert["webhook_url"] != webhook.URL {
		t.Fatalf("expected webhook URL to be persisted on alert rule, got %#v", alert["webhook_url"])
	}

	monitor := postJSON(t, client, server.URL+"/api/monitors", map[string]any{
		"name":      "Homepage",
		"type":      "http",
		"target":    "https://example.com",
		"schedule":  "*/5 * * * *",
		"agent_id":  "agent-001",
		"threshold": 2000,
	})
	monitorID := int64(monitor["id"].(float64))

	_ = postJSON(t, client, server.URL+"/api/monitors/"+strconv.FormatInt(monitorID, 10)+"/results", map[string]any{
		"status":     "unhealthy",
		"latency_ms": 250,
		"summary":    "slow response",
	})
	_ = postJSON(t, client, server.URL+"/api/monitors/"+strconv.FormatInt(monitorID, 10)+"/results", map[string]any{
		"status":     "healthy",
		"latency_ms": 40,
		"summary":    "recovered",
	})

	got := make([]map[string]any, 0, 2)
	deadline := time.After(3 * time.Second)
	for len(got) < 2 {
		select {
		case payload := <-deliveries:
			got = append(got, payload)
		case <-deadline:
			t.Fatalf("timed out waiting for webhook deliveries, got %d", len(got))
		}
	}

	seen := map[string]bool{}
	for _, payload := range got {
		event, ok := payload["event"].(string)
		if !ok {
			t.Fatalf("expected delivery event string, got %#v", payload["event"])
		}
		seen[event] = true
		rule, ok := payload["rule"].(map[string]any)
		if !ok {
			t.Fatalf("expected rule object, got %#v", payload["rule"])
		}
		if rule["name"] != "Homepage slow" {
			t.Fatalf("expected rule name in webhook payload, got %#v", rule["name"])
		}
		incident, ok := payload["incident"].(map[string]any)
		if !ok {
			t.Fatalf("expected incident object, got %#v", payload["incident"])
		}
		if event == "incident.triggered" && incident["status"] != "open" {
			t.Fatalf("expected triggered incident to be open, got %#v", incident["status"])
		}
		if event == "incident.resolved" && incident["status"] != "resolved" {
			t.Fatalf("expected resolved incident to be resolved, got %#v", incident["status"])
		}
	}
	if !seen["incident.triggered"] || !seen["incident.resolved"] {
		t.Fatalf("expected both triggered and resolved deliveries, got %#v", seen)
	}

	var count int
	if err := app.db.QueryRow(`SELECT COUNT(*) FROM alert_deliveries WHERE webhook_url = ?`, webhook.URL).Scan(&count); err != nil {
		t.Fatalf("count alert deliveries failed: %v", err)
	}
	if count != 2 {
		t.Fatalf("expected two alert deliveries, got %d", count)
	}

	rows, err := app.db.Query(`SELECT event, status, response_status, error_message FROM alert_deliveries WHERE webhook_url = ? ORDER BY id`, webhook.URL)
	if err != nil {
		t.Fatalf("query alert deliveries failed: %v", err)
	}
	defer rows.Close()
	var deliveryEvents []string
	for rows.Next() {
		var event, status, errorMessage string
		var responseStatus int
		if err := rows.Scan(&event, &status, &responseStatus, &errorMessage); err != nil {
			t.Fatalf("scan alert delivery failed: %v", err)
		}
		deliveryEvents = append(deliveryEvents, event)
		if status != "sent" {
			t.Fatalf("expected sent delivery, got %s", status)
		}
		if responseStatus != http.StatusNoContent {
			t.Fatalf("expected 204 webhook response, got %d", responseStatus)
		}
		if errorMessage != "" {
			t.Fatalf("expected empty delivery error, got %q", errorMessage)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate alert deliveries failed: %v", err)
	}
	if len(deliveryEvents) != 2 {
		t.Fatalf("expected two delivery rows, got %d", len(deliveryEvents))
	}
}

func TestTerminalSessionCRUD(t *testing.T) {
	app := newTestApp(t)
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	client := authedClient(t, server.URL)
	session := postJSON(t, client, server.URL+"/api/terminal/sessions", map[string]any{
		"agent_id": "agent-001",
		"tty":      "pts/9",
	})
	if session["agentId"] != "agent-001" {
		t.Fatalf("expected terminal session for agent-001, got %#v", session)
	}
	if session["wsPath"] == "" {
		t.Fatalf("expected websocket path, got %#v", session)
	}
	sessionID := int64(session["id"].(float64))

	req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/terminal/sessions/"+strconv.FormatInt(sessionID, 10), nil)
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("get terminal session failed: %v", err)
	}
	defer res.Body.Close()
	var detail map[string]any
	if err := json.NewDecoder(res.Body).Decode(&detail); err != nil {
		t.Fatalf("decode terminal session detail: %v", err)
	}
	if detail["status"] != "active" {
		t.Fatalf("expected active session detail, got %#v", detail["status"])
	}

	req, _ = http.NewRequest(http.MethodGet, server.URL+"/api/terminal/sessions", nil)
	res, err = client.Do(req)
	if err != nil {
		t.Fatalf("list terminal sessions failed: %v", err)
	}
	defer res.Body.Close()
	var list []map[string]any
	if err := json.NewDecoder(res.Body).Decode(&list); err != nil {
		t.Fatalf("decode terminal sessions: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("expected one terminal session, got %d", len(list))
	}
	if list[0]["status"] != "active" {
		t.Fatalf("expected active terminal session, got %#v", list[0]["status"])
	}

	req, _ = http.NewRequest(http.MethodDelete, server.URL+"/api/terminal/sessions/"+strconv.FormatInt(sessionID, 10)+"?reason=done", nil)
	res, err = client.Do(req)
	if err != nil {
		t.Fatalf("close terminal session failed: %v", err)
	}
	defer res.Body.Close()
	var closed map[string]any
	if err := json.NewDecoder(res.Body).Decode(&closed); err != nil {
		t.Fatalf("decode closed session: %v", err)
	}
	if closed["status"] != "closed" {
		t.Fatalf("expected closed session, got %#v", closed["status"])
	}
}

func TestTerminalSessionWebsocketSkeleton(t *testing.T) {
	app := newTestApp(t)
	server := httptest.NewServer(app.Handler())
	defer server.Close()

	agentConn, _, err := websocket.DefaultDialer.Dial("ws"+server.URL[len("http"):]+"/ws/agent", nil)
	if err != nil {
		t.Fatalf("dial agent websocket: %v", err)
	}
	defer agentConn.Close()
	if err := agentConn.WriteJSON(Envelope{Type: "hello", Version: "v1", AgentID: "agent-ws", SessionID: "sess-ws", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 1, Payload: map[string]any{"hostname": "term-node", "platform": "linux", "arch": "amd64"}}); err != nil {
		t.Fatalf("write terminal hello: %v", err)
	}
	if err := agentConn.WriteJSON(Envelope{Type: "auth", Version: "v1", AgentID: "agent-ws", SessionID: "sess-ws", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 2, Payload: map[string]any{"token": "agent-secret"}}); err != nil {
		t.Fatalf("write terminal auth: %v", err)
	}
	var authReply map[string]any
	if err := agentConn.ReadJSON(&authReply); err != nil {
		t.Fatalf("read terminal auth reply: %v", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			var frame map[string]any
			if err := agentConn.ReadJSON(&frame); err != nil {
				return
			}
			payload, _ := frame["payload"].(map[string]any)
			switch frame["type"] {
			case "terminal_open":
				_ = agentConn.WriteJSON(Envelope{Type: "terminal_data", Version: "v1", AgentID: "agent-ws", SessionID: "sess-ws", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 3, Payload: map[string]any{"session_id": payload["session_id"], "data": "terminal bridge connected"}})
			case "terminal_input":
				_ = agentConn.WriteJSON(Envelope{Type: "terminal_data", Version: "v1", AgentID: "agent-ws", SessionID: "sess-ws", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 4, Payload: map[string]any{"session_id": payload["session_id"], "data": payload["data"]}})
			case "terminal_resize":
				_ = agentConn.WriteJSON(Envelope{Type: "terminal_data", Version: "v1", AgentID: "agent-ws", SessionID: "sess-ws", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 5, Payload: map[string]any{"session_id": payload["session_id"], "data": "terminal resized"}})
			case "terminal_close":
				_ = agentConn.WriteJSON(Envelope{Type: "terminal_closed", Version: "v1", AgentID: "agent-ws", SessionID: "sess-ws", Timestamp: time.Now().UTC().Format(time.RFC3339), Seq: 6, Payload: map[string]any{"session_id": payload["session_id"], "reason": payload["reason"]}})
				return
			}
		}
	}()

	client := authedClient(t, server.URL)
	session := postJSON(t, client, server.URL+"/api/terminal/sessions", map[string]any{
		"agent_id": "agent-ws",
		"tty":      "pts/11",
	})
	sessionID := int64(session["id"].(float64))

	header := http.Header{}
	header.Set("X-Debug-Admin", "1")
	wsURL := "ws" + server.URL[len("http"):] + "/ws/terminal/" + strconv.FormatInt(sessionID, 10)
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, header)
	if err != nil {
		t.Fatalf("dial terminal websocket: %v", err)
	}
	defer conn.Close()

	var opened map[string]any
	if err := conn.ReadJSON(&opened); err != nil {
		t.Fatalf("read terminal session open frame: %v", err)
	}
	if opened["type"] != "terminal.session" {
		t.Fatalf("expected terminal.session, got %#v", opened["type"])
	}

	if err := conn.WriteJSON(map[string]any{
		"type": "terminal.input",
		"payload": map[string]any{
			"data": "echo hello",
		},
	}); err != nil {
		t.Fatalf("write terminal input: %v", err)
	}
	var echoed map[string]any
	if err := conn.ReadJSON(&echoed); err != nil {
		t.Fatalf("read terminal echo: %v", err)
	}
	if echoed["type"] != "terminal.data" {
		t.Fatalf("expected terminal.data, got %#v", echoed["type"])
	}

	if err := conn.WriteJSON(map[string]any{
		"type": "terminal.close",
		"payload": map[string]any{
			"reason": "done",
		},
	}); err != nil {
		t.Fatalf("write terminal close: %v", err)
	}
	var closed map[string]any
	for {
		if err := conn.ReadJSON(&closed); err != nil {
			t.Fatalf("read terminal closed frame: %v", err)
		}
		if closed["type"] == "terminal.closed" {
			break
		}
	}

	req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/terminal/sessions/"+strconv.FormatInt(sessionID, 10), nil)
	req.Header.Set("X-Debug-Admin", "1")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get terminal session after close failed: %v", err)
	}
	defer res.Body.Close()
	var afterClose map[string]any
	if err := json.NewDecoder(res.Body).Decode(&afterClose); err != nil {
		t.Fatalf("decode closed session detail: %v", err)
	}
	if afterClose["status"] != "closed" {
		t.Fatalf("expected closed status after websocket close, got %#v", afterClose["status"])
	}
	<-done
}

func newTestApp(t *testing.T) *App {
	t.Helper()
	cfg := Config{DBPath: filepath.Join(t.TempDir(), "zigprobe-test.db"), AdminUser: "admin", AdminPass: "admin123!", AgentToken: "agent-secret"}
	app, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	t.Cleanup(func() { _ = app.Close() })
	return app
}

func authedClient(t *testing.T, baseURL string) *http.Client {
	t.Helper()
	jar, err := newCookieJar()
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	client := &http.Client{Jar: jar}
	body, _ := json.Marshal(map[string]string{"username": "admin", "password": "admin123!"})
	res, err := client.Post(baseURL+"/api/auth/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("auth login: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected auth status 200, got %d", res.StatusCode)
	}
	return client
}

func postJSON(t *testing.T, client *http.Client, endpoint string, payload map[string]any) map[string]any {
	t.Helper()
	body, _ := json.Marshal(payload)
	res, err := client.Post(endpoint, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("post %s: %v", endpoint, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("expected success posting %s, got %d: %s", endpoint, res.StatusCode, string(body))
	}
	var out map[string]any
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatalf("decode %s response: %v", endpoint, err)
	}
	return out
}

func jsonNumberString(value int64) string {
	return strconv.FormatInt(value, 10)
}

func assertEventually(t *testing.T, timeout time.Duration, check func() bool, label string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", label)
}
