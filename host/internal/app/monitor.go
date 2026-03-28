package app

import (
	"log"
	"math/rand"
	"time"
)

func startMonitorScheduler(a *App) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-a.backgroundCtx.Done():
			return
		case <-ticker.C:
			a.runAgentMonitors()
		}
	}
}

func (a *App) runAgentMonitors() {
	type scheduledMonitor struct {
		id        int64
		typ       string
		target    string
		schedule  string
		agentID   string
		threshold int64
	}
	rows, err := a.db.Query(`SELECT id, type, target, schedule, agent_id, threshold FROM monitor_targets ORDER BY id`)
	if err != nil {
		log.Printf("monitor scheduler db query error: %v", err)
		return
	}
	var monitors []scheduledMonitor
	for rows.Next() {
		var monitor scheduledMonitor
		if err := rows.Scan(&monitor.id, &monitor.typ, &monitor.target, &monitor.schedule, &monitor.agentID, &monitor.threshold); err != nil {
			continue
		}
		monitors = append(monitors, monitor)
	}
	_ = rows.Close()

	for _, monitor := range monitors {
		interval := parseMonitorSchedule(monitor.schedule)
		if interval <= 0 {
			continue
		}
		_, _, checkedAt := a.monitorLatest(monitor.id)
		if checkedAt != "" {
			lastChecked, err := time.Parse(time.RFC3339, checkedAt)
			if err == nil && time.Since(lastChecked) < interval {
				continue
			}
		}

		targetAgentID := monitor.agentID
		if targetAgentID == "" {
			agents := a.activeAgents()
			if len(agents) == 0 {
				_ = a.recordMonitorResult(monitor.id, "critical", 0, "no active agents available to run probe", nowUTC())
				continue
			}
			targetAgentID = agents[rand.Intn(len(agents))]
		} else {
			a.mu.RLock()
			_, online := a.agentConns[targetAgentID]
			a.mu.RUnlock()
			if !online {
				_ = a.recordMonitorResult(monitor.id, "critical", 0, "assigned agent is offline", nowUTC())
				continue
			}
		}

		a.sendAgentEnvelope(targetAgentID, "probe_assign", map[string]any{
			"target_id": monitor.id,
			"type":      monitor.typ,
			"target":    monitor.target,
			"threshold": monitor.threshold,
		})
	}
}
