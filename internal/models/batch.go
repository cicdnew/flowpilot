package models

import (
	"strings"
	"time"
)

// MaxBatchSize is the maximum number of URLs allowed in a single batch.
const MaxBatchSize = 10000

// AdvancedBatchInput holds the configuration for creating batch tasks
// from a recorded flow with shared steps.
type AdvancedBatchInput struct {
	FlowID             string             `json:"flowId"`
	URLs               []string           `json:"urls"`
	NamingTemplate     string             `json:"namingTemplate"` // e.g. "{{index}} - {{domain}}"
	Priority           int                `json:"priority"`
	Proxy              ProxyConfig        `json:"proxy"`
	Proxies            []ProxyConfig      `json:"proxies,omitempty"`
	Tags               []string           `json:"tags,omitempty"`
	ProxyCountry       string             `json:"proxyCountry,omitempty"`
	ProxyFallback      string             `json:"proxyFallback,omitempty"`
	UniqueProxyPerTask bool               `json:"uniqueProxyPerTask,omitempty"`
	IsolatedProcess    bool               `json:"isolatedProcess,omitempty"`
	BrowserProfileID   string             `json:"browserProfileId,omitempty"`
	SkipHistorySeed    bool               `json:"skipHistorySeed,omitempty"`
	AutoStart          bool               `json:"autoStart"`
	Timeout            int                `json:"timeout,omitempty"` // total task timeout in seconds, 0 = default
	LoggingPolicy      *TaskLoggingPolicy `json:"loggingPolicy,omitempty"`
}

// BatchGroup tracks a group of tasks created together from one batch operation.
type BatchGroup struct {
	ID        string    `json:"id"`
	FlowID    string    `json:"flowId"`
	TaskIDs   []string  `json:"taskIds"`
	Total     int       `json:"total"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
}

// BatchProgress reports aggregate execution status for a batch group.
type BatchProgress struct {
	BatchID   string `json:"batchId"`
	Total     int    `json:"total"`
	Pending   int    `json:"pending"`
	Queued    int    `json:"queued"`
	Running   int    `json:"running"`
	Completed int    `json:"completed"`
	Failed    int    `json:"failed"`
	Cancelled int    `json:"cancelled"`
}

// ValidateBatchTemplate checks that only supported variables are used in a template string.
func ValidateBatchTemplate(template string) bool {
	allowed := []string{"{{url}}", "{{domain}}", "{{index}}", "{{name}}"}
	for strings.Contains(template, "{{") {
		start := strings.Index(template, "{{")
		end := strings.Index(template[start+2:], "}}")
		if end == -1 {
			return false
		}
		end = start + 2 + end
		expr := template[start : end+2]
		valid := false
		for _, a := range allowed {
			if expr == a {
				valid = true
				break
			}
		}
		if !valid {
			return false
		}
		template = template[end+2:]
	}
	return true
}
