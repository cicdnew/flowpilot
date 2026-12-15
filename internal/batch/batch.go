package batch

import (
	"context"
	"fmt"
	"strings"
	"time"

	"flowpilot/internal/database"
	"flowpilot/internal/models"
	"flowpilot/internal/validation"

	"github.com/google/uuid"
)

// Engine creates batch tasks from recorded flows.
type Engine struct {
	db *database.DB
}

// New creates a batch engine.
func New(db *database.DB) *Engine {
	return &Engine{db: db}
}

// CreateBatchFromFlow creates tasks from a flow with shared steps and returns the batch ID.
func (e *Engine) CreateBatchFromFlow(ctx context.Context, flow models.RecordedFlow, input models.AdvancedBatchInput) (models.BatchGroup, []models.Task, error) {
	if err := validation.ValidateBatchInput(input); err != nil {
		return models.BatchGroup{}, nil, err
	}

	steps := models.FlowToTaskSteps(flow)
	batchID := uuid.New().String()
	nameTemplate := input.NamingTemplate
	if strings.TrimSpace(nameTemplate) == "" {
		nameTemplate = defaultNameTemplate()
	}
	if !validateTemplate(nameTemplate) {
		return models.BatchGroup{}, nil, fmt.Errorf("invalid naming template")
	}

	tx, err := e.db.BeginTx(ctx)
	if err != nil {
		return models.BatchGroup{}, nil, fmt.Errorf("begin batch tx: %w", err)
	}
	defer tx.Rollback()

	created := make([]models.Task, 0, len(input.URLs))
	for i, rawURL := range input.URLs {
		index := i + 1
		vars := templateVars{
			URL:    rawURL,
			Domain: extractDomain(rawURL),
			Index:  index,
		}
		name := applyTemplate(nameTemplate, vars)
		vars.Name = name

		proxyConfig := input.Proxy
		if i < len(input.Proxies) {
			proxyConfig = input.Proxies[i]
		}
		if strings.TrimSpace(input.ProxyCountry) != "" {
			proxyConfig.Server = ""
			proxyConfig.Username = ""
			proxyConfig.Password = ""
			proxyConfig.Geo = strings.ToUpper(strings.TrimSpace(input.ProxyCountry))
		}
		if strings.TrimSpace(input.ProxyFallback) != "" {
			proxyConfig.Fallback = models.ProxyRoutingFallback(input.ProxyFallback)
		}
		if input.UniqueProxyPerTask && proxyConfig.Server == "" {
			proxyConfig.Unique = true
			if proxyConfig.Fallback == "" {
				proxyConfig.Fallback = models.ProxyFallbackStrict
			}
		}

		adjustedSteps := make([]models.TaskStep, len(steps))
		for sIdx, step := range steps {
			stepCopy := step
			stepCopy.Value = applyTemplate(stepCopy.Value, vars)
			stepCopy.Selector = applyTemplate(stepCopy.Selector, vars)
			adjustedSteps[sIdx] = stepCopy
		}

		if len(adjustedSteps) > 0 && adjustedSteps[0].Action == models.ActionNavigate && strings.TrimSpace(adjustedSteps[0].Value) == "" {
			adjustedSteps[0].Value = rawURL
		}

		task := models.Task{
			ID:              uuid.New().String(),
			Name:            name,
			URL:             rawURL,
			Steps:           adjustedSteps,
			Proxy:           proxyConfig,
			Priority:        models.TaskPriority(input.Priority),
			Status:          models.TaskStatusPending,
			MaxRetries:      3,
			Tags:            input.Tags,
			CreatedAt:       time.Now(),
			BatchID:         batchID,
			FlowID:          flow.ID,
			Timeout:          input.Timeout,
			LoggingPolicy:    input.LoggingPolicy,
			IsolatedBrowser:  input.IsolatedProcess || input.UniqueProxyPerTask,
			BrowserProfileID: input.BrowserProfileID,
			SkipHistorySeed:  input.SkipHistorySeed,
		}

		if err := e.db.CreateTaskTx(ctx, tx, task); err != nil {
			return models.BatchGroup{}, nil, fmt.Errorf("create task %d: %w", i, err)
		}
		created = append(created, task)
	}

	group := models.BatchGroup{
		ID:      batchID,
		FlowID:  flow.ID,
		TaskIDs: collectTaskIDs(created),
		Total:   len(created),
		Name:    flow.Name,
	}
	if err := e.db.CreateBatchGroupTx(ctx, tx, group); err != nil {
		return models.BatchGroup{}, nil, fmt.Errorf("create batch group: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return models.BatchGroup{}, nil, fmt.Errorf("commit batch tx: %w", err)
	}

	return group, created, nil
}

func collectTaskIDs(tasks []models.Task) []string {
	ids := make([]string, len(tasks))
	for i, t := range tasks {
		ids[i] = t.ID
	}
	return ids
}
