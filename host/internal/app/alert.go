package app

import (
	"database/sql"
	"log"
	"time"
)

func startAlertEngine(a *App) {
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-a.backgroundCtx.Done():
			return
		case <-ticker.C:
			a.evaluateAllAlertRules()
		}
	}
}

func (a *App) evaluateAllAlertRules() {
	type alertRule struct {
		id        int64
		name      string
		target    string
		condition string
	}
	rows, err := a.db.Query(`SELECT id, name, target, condition FROM alert_rules`)
	if err != nil {
		log.Printf("alert engine db query error: %v", err)
		return
	}
	var rules []alertRule
	for rows.Next() {
		var rule alertRule
		if err := rows.Scan(&rule.id, &rule.name, &rule.target, &rule.condition); err != nil {
			continue
		}
		rules = append(rules, rule)
	}
	_ = rows.Close()

	for _, rule := range rules {
		if rule.condition == "agent_offline" {
			a.evaluateAgentOfflineRule(rule.id, rule.target)
		} else if rule.condition == "monitor_fail" {
			a.evaluateMonitorFailRule(rule.id, rule.target)
		}
	}
}

func (a *App) evaluateAgentOfflineRule(ruleID int64, target string) {
	query := `SELECT id, status, last_seen_at FROM agents`
	args := []any{}
	if target != "all" && target != "*" && target != "" {
		query += ` WHERE id = ?`
		args = append(args, target)
	}

	rows, err := a.db.Query(query, args...)
	if err != nil {
		return
	}

	type agentState struct {
		id        string
		isOffline bool
	}
	var states []agentState

	for rows.Next() {
		var agentID, status, lastSeen string
		if err := rows.Scan(&agentID, &status, &lastSeen); err != nil {
			continue
		}

		isOffline := status == "offline"
		if !isOffline {
			// check if last_seen_at is older than 3 minutes
			t, err := time.Parse(time.RFC3339, lastSeen)
			if err == nil && time.Since(t) > 3*time.Minute {
				isOffline = true
			}
		}
		states = append(states, agentState{id: agentID, isOffline: isOffline})
	}
	rows.Close()

	for _, s := range states {
		if s.isOffline {
			a.triggerIncident(ruleID, 0, s.id, "agent "+s.id, "agent is offline")
		} else {
			a.resolveIncident(ruleID, 0, s.id)
		}
	}
}

func (a *App) evaluateMonitorFailRule(ruleID int64, target string) {
	query := `SELECT monitor_id, agent_id, target, status, summary FROM monitor_results_latest`

	rows, err := a.db.Query(query)
	if err != nil {
		return
	}

	type monitorState struct {
		monitorID int64
		agentID   string
		target    string
		summary   string
		isFail    bool
	}
	var states []monitorState

	for rows.Next() {
		var monitorID int64
		var agentID, monitorTarget, status, summary string
		if err := rows.Scan(&monitorID, &agentID, &monitorTarget, &status, &summary); err != nil {
			continue
		}

		isFail := status == "critical" || status == "failed"
		states = append(states, monitorState{
			monitorID: monitorID,
			agentID:   agentID,
			target:    monitorTarget,
			summary:   summary,
			isFail:    isFail,
		})
	}
	rows.Close()

	for _, s := range states {
		if s.isFail {
			a.triggerIncident(ruleID, s.monitorID, s.agentID, s.target, s.summary)
		} else {
			a.resolveIncident(ruleID, s.monitorID, s.agentID)
		}
	}
}

func (a *App) triggerIncident(ruleID, monitorID int64, agentID, target, summary string) {
	var id int64
	err := a.db.QueryRow(`SELECT id FROM alert_incidents WHERE rule_id = ? AND agent_id = ? AND monitor_id = ? AND status = 'open'`, ruleID, agentID, monitorID).Scan(&id)
	if err == nil {
		// Already open, just update last_result_at
		_, _ = a.db.Exec(`UPDATE alert_incidents SET last_result_at = ? WHERE id = ?`, nowUTC(), id)
		return
	}

	if err == sql.ErrNoRows {
		res, err := a.db.Exec(`INSERT INTO alert_incidents(rule_id, monitor_id, agent_id, target, status, summary, triggered_at, last_result_at) VALUES(?, ?, ?, ?, 'open', ?, ?, ?)`,
			ruleID, monitorID, agentID, target, summary, nowUTC(), nowUTC())
		if err == nil {
			incidentID, _ := res.LastInsertId()
			_ = a.recordAlertDeliveryLocal(ruleID, incidentID, "triggered")
		}
	}
}

func (a *App) resolveIncident(ruleID, monitorID int64, agentID string) {
	var id int64
	err := a.db.QueryRow(`SELECT id FROM alert_incidents WHERE rule_id = ? AND agent_id = ? AND monitor_id = ? AND status = 'open'`, ruleID, agentID, monitorID).Scan(&id)
	if err == nil {
		// Found open incident, resolve it
		_, _ = a.db.Exec(`UPDATE alert_incidents SET status = 'resolved', resolved_at = ? WHERE id = ?`, nowUTC(), id)
		_ = a.recordAlertDeliveryLocal(ruleID, id, "resolved")
	}
}

func (a *App) recordAlertDeliveryLocal(ruleID, incidentID int64, event string) error {
	_, err := a.db.Exec(`INSERT INTO alert_deliveries(rule_id, incident_id, event, webhook_url, status, request_body, response_status, response_body, error_message, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ruleID, incidentID, event, "", "delivered", "{}", 200, "ok", "", nowUTC())
	return err
}
