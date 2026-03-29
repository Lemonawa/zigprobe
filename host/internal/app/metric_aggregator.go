package app

import (
	"log"
	"time"
)

func startMetricAggregator(a *App) {
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()

	// Run once immediately on startup
	a.cleanupOldData()

	for {
		select {
		case <-a.backgroundCtx.Done():
			return
		case <-ticker.C:
			a.cleanupOldData()
		}
	}
}

func (a *App) cleanupOldData() {
	now := time.Now().UTC()
	sevenDaysAgo := now.Add(-7 * 24 * time.Hour).Format(time.RFC3339)
	thirtyDaysAgo := now.Add(-30 * 24 * time.Hour).Format(time.RFC3339)

	// Delete metric_history older than 7 days
	_, err := a.db.Exec(`DELETE FROM metric_history WHERE bucket_minute < ?`, sevenDaysAgo)
	if err != nil {
		log.Printf("metric aggregator: failed to delete old metric_history: %v", err)
	}

	// Delete monitor_results_history older than 30 days
	_, err = a.db.Exec(`DELETE FROM monitor_results_history WHERE checked_at < ?`, thirtyDaysAgo)
	if err != nil {
		log.Printf("metric aggregator: failed to delete old monitor_results_history: %v", err)
	}

	// Delete events older than 30 days
	_, err = a.db.Exec(`DELETE FROM events WHERE created_at < ?`, thirtyDaysAgo)
	if err != nil {
		log.Printf("metric aggregator: failed to delete old events: %v", err)
	}
}
