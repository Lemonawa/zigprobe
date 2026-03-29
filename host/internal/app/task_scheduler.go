package app

import (
	"log"
	"strconv"
	"strings"
	"time"
)

func startTaskScheduler(app *App) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-app.backgroundCtx.Done():
			return
		case <-ticker.C:
			runScheduledTasks(app)
		}
	}
}

func runScheduledTasks(app *App) {
	type scheduledTask struct {
		id         int64
		agentID    string
		command    string
		schedule   string
		timeoutSec int64
	}

	rows, err := app.db.Query(`SELECT id, agent_id, command, schedule, timeout_sec FROM tasks WHERE schedule != 'manual' AND schedule != '' ORDER BY id`)
	if err != nil {
		log.Printf("task scheduler query error: %v", err)
		return
	}
	var tasks []scheduledTask
	for rows.Next() {
		var task scheduledTask
		if err := rows.Scan(&task.id, &task.agentID, &task.command, &task.schedule, &task.timeoutSec); err != nil {
			continue
		}
		tasks = append(tasks, task)
	}
	_ = rows.Close()

	for _, task := range tasks {
		interval := parseTaskSchedule(task.schedule)
		if interval <= 0 {
			continue
		}

		var startedAt string
		err := app.db.QueryRow(`SELECT started_at FROM task_runs WHERE task_id = ? ORDER BY id DESC LIMIT 1`, task.id).Scan(&startedAt)
		
		shouldRun := false
		if err != nil || startedAt == "" {
			shouldRun = true
		} else {
			lastStarted, parseErr := time.Parse(time.RFC3339, startedAt)
			if parseErr != nil || time.Since(lastStarted) >= interval {
				shouldRun = true
			}
		}

		if shouldRun {
			_, err := app.db.Exec(`INSERT INTO task_runs(task_id, agent_id, status, command, started_at, duration, output) VALUES(?, ?, ?, ?, ?, ?, ?)`,
				task.id, task.agentID, "scheduled", task.command, nowUTC(), "0 ms", "scheduled by background runner")
			if err != nil {
				log.Printf("failed to insert task_run: %v", err)
				continue
			}
			
			app.sendAgentEnvelope(task.agentID, "task_assign", map[string]any{
				"task_id":     strconv.FormatInt(task.id, 10),
				"command":     task.command,
				"timeout_sec": task.timeoutSec,
			})
			_ = app.recordEvent(task.agentID, "task_scheduled", "background task dispatch")
		}
	}
}

func parseTaskSchedule(schedule string) time.Duration {
	schedule = strings.TrimSpace(schedule)
	if schedule == "" {
		return 0
	}
	if strings.HasPrefix(schedule, "every:") {
		d, err := time.ParseDuration(strings.TrimPrefix(schedule, "every:"))
		if err == nil {
			return d
		}
		return 0
	}
	fields := strings.Fields(schedule)
	if len(fields) == 5 && strings.HasPrefix(fields[0], "*/") {
		minutes, err := strconv.Atoi(strings.TrimPrefix(fields[0], "*/"))
		if err == nil && minutes > 0 {
			return time.Duration(minutes) * time.Minute
		}
	}
	return 0
}
