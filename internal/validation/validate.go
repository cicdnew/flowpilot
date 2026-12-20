package validation

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"unicode"

	"flowpilot/internal/models"
	"flowpilot/internal/plugin"
)

var (
	ErrEmptyName            = errors.New("name must not be empty")
	ErrNameTooLong          = errors.New("name must not exceed 255 characters")
	ErrNameControlChars     = errors.New("name must not contain control characters")
	ErrEmptyURL             = errors.New("url must not be empty")
	ErrInvalidURLScheme     = errors.New("url must use http or https scheme")
	ErrInvalidURL           = errors.New("url is not valid")
	ErrNoSteps              = errors.New("at least one step is required")
	ErrInvalidStepAction    = errors.New("invalid step action")
	ErrStepMissingValue     = errors.New("step requires a value")
	ErrStepInvalidURL       = errors.New("step navigate value must be a valid http/https url")
	ErrStepMissingSelector  = errors.New("step requires a non-empty selector")
	ErrEvalNotAllowed       = errors.New("eval steps are not allowed unless explicitly enabled")
	ErrEmptyServer          = errors.New("proxy server must not be empty")
	ErrInvalidServer        = errors.New("proxy server must be in host:port format")
	ErrInvalidPriority      = errors.New("priority must be 1, 5, or 10")
	ErrInvalidProtocol      = errors.New("protocol must be http, https, socks5, or socks5h")
	ErrTooManyTags          = errors.New("too many tags (max 20)")
	ErrTagTooLong           = errors.New("tag must not exceed 50 characters")
	ErrTagEmpty             = errors.New("tag must not be empty")
	ErrTagControlChars      = errors.New("tag must not contain control characters")
	ErrInvalidStatus        = errors.New("invalid task status")
	ErrInvalidBatchSize     = errors.New("batch size exceeds limit")
	ErrInvalidTemplate      = errors.New("invalid naming template")
	ErrInvalidPage          = errors.New("page must be a positive integer")
	ErrInvalidPageSize      = errors.New("pageSize must be between 1 and 200")
	ErrInvalidFilterStatus  = errors.New("invalid filter status")
	ErrTagFilterTooLong     = errors.New("tag filter must not exceed 50 characters")
	ErrTagFilterControl     = errors.New("tag filter must not contain control characters")
	ErrInvalidTimeout       = errors.New("timeout must be between 0 and 3600 seconds")
	ErrInvalidMaxExecLogs   = errors.New("maxExecutionLogs must be between 0 and 5000")
	ErrInvalidProxyFallback = errors.New("proxy fallback must be strict, any_healthy, or direct")
)

const errStepFmt = "step %d: %w"

var validActions = func() map[models.StepAction]bool {
	actions := make(map[models.StepAction]bool, len(models.SupportedStepActions()))
	for _, action := range models.SupportedStepActions() {
		actions[action] = true
	}
	return actions
}()

var selectorRequiredActions = map[models.StepAction]bool{
	models.ActionClick:          true,
	models.ActionType:           true,
	models.ActionExtract:        true,
	models.ActionSelect:         true,
	models.ActionIfElement:      true,
	models.ActionIfText:         true,
	models.ActionSolveCaptcha:   true,
	models.ActionDoubleClick:    true,
	models.ActionFileUpload:     true,
	models.ActionScrollIntoView: true,
	models.ActionSubmitForm:     true,
	models.ActionWaitNotPresent: true,
	models.ActionWaitEnabled:    true,
	models.ActionGetAttributes:  true,
}

var valueRequiredActions = map[models.StepAction]bool{
	models.ActionNavigate:      true,
	models.ActionScroll:        true,
	models.ActionEval:          true,
	models.ActionSolveCaptcha:  true,
	models.ActionFileUpload:    true,
	models.ActionWaitFunction:  true,
	models.ActionEmulateDevice: true,
}

var validPriorities = map[models.TaskPriority]bool{
	models.PriorityLow:    true,
	models.PriorityNormal: true,
	models.PriorityHigh:   true,
}

var validProtocols = map[models.ProxyProtocol]bool{
	models.ProxyHTTP:    true,
	models.ProxyHTTPS:   true,
	models.ProxySOCKS5:  true,
	models.ProxySOCKS5H: true,
}

var validProxyFallbacks = map[models.ProxyRoutingFallback]bool{
	models.ProxyFallbackStrict: true,
	models.ProxyFallbackAny:    true,
	models.ProxyFallbackDirect: true,
}

func ValidatePagination(page, pageSize int, status, tag string) error {
	if page < 1 {
		return ErrInvalidPage
	}
	if pageSize < 1 || pageSize > 200 {
		return ErrInvalidPageSize
	}
	if status != "" && status != "all" {
		if !validStatuses[status] {
			return fmt.Errorf("%w: %s", ErrInvalidFilterStatus, status)
		}
	}
	if tag != "" {
		if len(tag) > 50 {
			return ErrTagFilterTooLong
		}
		for _, r := range tag {
			if unicode.IsControl(r) {
				return ErrTagFilterControl
			}
		}
	}
	return nil
}

// ValidateTaskName checks that the name is non-empty, within bounds, and has no control characters.
func ValidateTaskName(name string) error {
	if strings.TrimSpace(name) == "" {
		return ErrEmptyName
	}
	if len(name) > 255 {
		return ErrNameTooLong
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return ErrNameControlChars
		}
	}
	return nil
}

// ValidateTaskURL checks that the URL is valid and uses http or https.
func ValidateTaskURL(rawURL string) error {
	if strings.TrimSpace(rawURL) == "" {
		return ErrEmptyURL
	}
	u, err := url.ParseRequestURI(rawURL)
	if err != nil {
		return fmt.Errorf("validate task url: %w", ErrInvalidURL)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ErrInvalidURLScheme
	}
	if u.Host == "" {
		return fmt.Errorf("validate task url: %w", ErrInvalidURL)
	}
	return nil
}

// validateSingleStep validates a single task step at the given index.
func validateSingleStep(i int, step models.TaskStep, allowEval bool) error {
	if !validActions[step.Action] {
		return validatePluginStep(i, step)
	}
	if step.Action == models.ActionEval && !allowEval {
		return fmt.Errorf(errStepFmt, i, ErrEvalNotAllowed)
	}
	if valueRequiredActions[step.Action] && strings.TrimSpace(step.Value) == "" {
		return fmt.Errorf(errStepFmt, i, ErrStepMissingValue)
	}
	if step.Action == models.ActionNavigate {
		if err := ValidateTaskURL(step.Value); err != nil {
			return fmt.Errorf(errStepFmt, i, ErrStepInvalidURL)
		}
	}
	if selectorRequiredActions[step.Action] && strings.TrimSpace(step.Selector) == "" {
		return fmt.Errorf(errStepFmt, i, ErrStepMissingSelector)
	}
	return nil
}

func validatePluginStep(i int, step models.TaskStep) error {
	spec, ok := plugin.Default().Action(step.Action)
	if !ok {
		return fmt.Errorf("step %d: unknown action %s: %w", i+1, step.Action, ErrInvalidStepAction)
	}
	if spec.ValueRequired && strings.TrimSpace(step.Value) == "" {
		return fmt.Errorf(errStepFmt, i, ErrStepMissingValue)
	}
	if spec.SelectorRequired && strings.TrimSpace(step.Selector) == "" {
		return fmt.Errorf(errStepFmt, i, ErrStepMissingSelector)
	}
	return nil
}

// ValidateTaskSteps checks that each step has a valid action and required fields.
// allowEval controls whether eval steps are permitted.
func ValidateTaskSteps(steps []models.TaskStep, allowEval bool) error {
	if len(steps) == 0 {
		return ErrNoSteps
	}
	for i, step := range steps {
		if err := validateSingleStep(i, step, allowEval); err != nil {
			return err
		}
	}
	return nil
}

// validateProxyServer checks that the server is in valid host:port format.
func validateProxyServer(server string) error {
	if strings.TrimSpace(server) == "" {
		return ErrEmptyServer
	}
	host, port, err := net.SplitHostPort(server)
	if err != nil {
		return fmt.Errorf("validate proxy server: %w", ErrInvalidServer)
	}
	if host == "" || port == "" {
		return fmt.Errorf("validate proxy server: %w", ErrInvalidServer)
	}
	return nil
}

// ValidatePriority checks that the priority is a valid value (1, 5, or 10).
func ValidatePriority(priority models.TaskPriority) error {
	if !validPriorities[priority] {
		return ErrInvalidPriority
	}
	return nil
}

// validateProxyProtocol checks that the protocol is http, https, or socks5.
func validateProxyProtocol(protocol models.ProxyProtocol) error {
	if !validProtocols[protocol] {
		return ErrInvalidProtocol
	}
	return nil
}

// ValidateTags checks that tags are reasonable in length and content.
func ValidateTags(tags []string) error {
	if len(tags) > 20 {
		return ErrTooManyTags
	}
	for i, tag := range tags {
		trimmed := strings.TrimSpace(tag)
		if trimmed == "" {
			return fmt.Errorf("tag %d: %w", i, ErrTagEmpty)
		}
		if len(tag) > 50 {
			return fmt.Errorf("tag %d: %w", i, ErrTagTooLong)
		}
		for _, r := range tag {
			if unicode.IsControl(r) {
				return fmt.Errorf("tag %d: %w", i, ErrTagControlChars)
			}
		}
	}
	return nil
}

// ValidateTimeout checks that the timeout value is within acceptable bounds.
// A timeout of 0 means "use default" and is valid.
func ValidateTimeout(timeout int) error {
	if timeout < 0 || timeout > 3600 {
		return ErrInvalidTimeout
	}
	return nil
}

// ValidateTaskLoggingPolicy checks that optional logging limits stay within supported bounds.
// A maxExecutionLogs value of 0 means "use default" and is valid.
func ValidateTaskLoggingPolicy(policy *models.TaskLoggingPolicy) error {
	if policy == nil {
		return nil
	}
	if policy.MaxExecutionLogs < 0 || policy.MaxExecutionLogs > 5000 {
		return ErrInvalidMaxExecLogs
	}
	return nil
}

// ValidateTask validates all fields of a task for creation.
// allowEval controls whether eval steps are permitted.
func ValidateTask(name, rawURL string, steps []models.TaskStep, priority models.TaskPriority, allowEval bool) error {
	if err := ValidateTaskName(name); err != nil {
		return fmt.Errorf("validate task: %w", err)
	}
	if err := ValidateTaskURL(rawURL); err != nil {
		return fmt.Errorf("validate task: %w", err)
	}
	if err := ValidateTaskSteps(steps, allowEval); err != nil {
		return fmt.Errorf("validate task: %w", err)
	}
	if err := ValidatePriority(priority); err != nil {
		return fmt.Errorf("validate task: %w", err)
	}
	return nil
}

// ValidateProxy validates proxy server and protocol for creation.
func ValidateProxy(server string, protocol models.ProxyProtocol) error {
	if err := validateProxyServer(server); err != nil {
		return fmt.Errorf("validate proxy: %w", err)
	}
	if err := validateProxyProtocol(protocol); err != nil {
		return fmt.Errorf("validate proxy: %w", err)
	}
	return nil
}

// validateProxyFallback checks that the optional auto-routing fallback mode is supported.
func validateProxyFallback(fallback models.ProxyRoutingFallback) error {
	if fallback == "" {
		return nil
	}
	if !validProxyFallbacks[fallback] {
		return ErrInvalidProxyFallback
	}
	return nil
}

// ValidateProxyConfig validates an optional task/schedule proxy configuration.
// Empty config means direct connection and is valid.
func ValidateProxyConfig(cfg models.ProxyConfig) error {
	hasServer := strings.TrimSpace(cfg.Server) != ""
	hasServerDependentFields := cfg.Protocol != "" || strings.TrimSpace(cfg.Username) != "" || strings.TrimSpace(cfg.Password) != ""

	if hasServer {
		if err := validateProxyServer(cfg.Server); err != nil {
			return fmt.Errorf("validate proxy config: %w", err)
		}
		if cfg.Protocol != "" {
			if err := validateProxyProtocol(cfg.Protocol); err != nil {
				return fmt.Errorf("validate proxy config: %w", err)
			}
		}
	} else if hasServerDependentFields {
		return fmt.Errorf("validate proxy config: %w", ErrEmptyServer)
	}

	if err := validateProxyFallback(cfg.Fallback); err != nil {
		return fmt.Errorf("validate proxy config: %w", err)
	}
	return nil
}

// validStatuses defines the set of valid task status values.
var validStatuses = map[string]bool{
	"pending":   true,
	"queued":    true,
	"running":   true,
	"completed": true,
	"failed":    true,
	"cancelled": true,
	"retrying":  true,
}

// ValidateStatus checks that the status is a valid task status value.
func ValidateStatus(status string) error {
	if !validStatuses[status] {
		return fmt.Errorf("%w: %s", ErrInvalidStatus, status)
	}
	return nil
}

// ValidateBatchInput validates batch creation inputs.
func ValidateBatchInput(input models.AdvancedBatchInput) error {
	if len(input.URLs) == 0 {
		return fmt.Errorf("batch input: %w", ErrEmptyURL)
	}
	if len(input.URLs) > models.MaxBatchSize {
		return fmt.Errorf("batch input: %w", ErrInvalidBatchSize)
	}
	if strings.TrimSpace(input.FlowID) == "" {
		return fmt.Errorf("batch input: flowId is required")
	}
	if err := ValidatePriority(models.TaskPriority(input.Priority)); err != nil {
		return fmt.Errorf("batch input: %w", err)
	}
	for i, rawURL := range input.URLs {
		if err := ValidateTaskURL(rawURL); err != nil {
			return fmt.Errorf("batch input url %d: %w", i, err)
		}
	}
	if input.NamingTemplate != "" && !models.ValidateBatchTemplate(input.NamingTemplate) {
		return fmt.Errorf("batch input: %w", ErrInvalidTemplate)
	}
	if err := ValidateTags(input.Tags); err != nil {
		return fmt.Errorf("batch input: %w", err)
	}
	if err := ValidateProxyConfig(input.Proxy); err != nil {
		return fmt.Errorf("batch input: %w", err)
	}
	if input.ProxyFallback != "" {
		if err := validateProxyFallback(models.ProxyRoutingFallback(input.ProxyFallback)); err != nil {
			return fmt.Errorf("batch input: %w", err)
		}
	}
	for i, p := range input.Proxies {
		if err := ValidateProxyConfig(p); err != nil {
			return fmt.Errorf("batch input proxy %d: %w", i, err)
		}
	}
	if err := ValidateTimeout(input.Timeout); err != nil {
		return fmt.Errorf("batch input: %w", err)
	}
	if err := ValidateTaskLoggingPolicy(input.LoggingPolicy); err != nil {
		return fmt.Errorf("batch input: %w", err)
	}
	if strings.TrimSpace(input.BrowserProfileID) != "" {
		if err := ValidateBrowserProfileID(input.BrowserProfileID); err != nil {
			return fmt.Errorf("batch input: %w", err)
		}
	}
	return nil
}

// ValidateBrowserProfileID verifies a browser profile identifier is safe and bounded.
func ValidateBrowserProfileID(id string) error {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" || len(trimmed) > 64 {
		return fmt.Errorf("profile id must be 1-64 characters")
	}
	for _, r := range trimmed {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if !isAlphaNum && r != '-' && r != '_' {
			return fmt.Errorf("profile id contains invalid character %q", r)
		}
	}
	return nil
}

// ValidateHistoryImportMode verifies the history import conflict policy.
func ValidateHistoryImportMode(mode string) error {
	switch models.BrowserHistoryImportMode(strings.TrimSpace(mode)) {
	case "", models.HistoryImportMerge, models.HistoryImportReplace:
		return nil
	default:
		return fmt.Errorf("import mode must be merge or replace")
	}
}

// ValidateHistoryURL checks that an imported URL uses http or https safely.
func ValidateHistoryURL(rawURL string) error {
	return ValidateTaskURL(rawURL)
}
