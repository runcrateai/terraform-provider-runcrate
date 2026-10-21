// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
)

// ─── SSH keys ───────────────────────────────────────────────────────────────

// SSHKey is a public key machines are launched with.
type SSHKey struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
	Type        string `json:"type"`
	CreatedAt   string `json:"createdAt"`
}

// SSHKeyCreate is the POST /ssh-keys body.
type SSHKeyCreate struct {
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
	Type      string `json:"type,omitempty"`
}

func (c *Client) ListSSHKeys(ctx context.Context) ([]SSHKey, error) {
	var out []SSHKey
	_, err := c.Do(ctx, http.MethodGet, "/ssh-keys", nil, nil, &out)
	return out, err
}

func (c *Client) CreateSSHKey(ctx context.Context, in SSHKeyCreate) (*SSHKey, error) {
	var out SSHKey
	if _, err := c.Do(ctx, http.MethodPost, "/ssh-keys", nil, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetSSHKey finds a key in the list (the API has no single-key read); a missing key is a 404.
func (c *Client) GetSSHKey(ctx context.Context, id string) (*SSHKey, error) {
	keys, err := c.ListSSHKeys(ctx)
	if err != nil {
		return nil, err
	}
	for i := range keys {
		if keys[i].ID == id {
			return &keys[i], nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Code: "not_found", Message: "SSH key not found"}
}

func (c *Client) DeleteSSHKey(ctx context.Context, id string) error {
	_, err := c.Do(ctx, http.MethodDelete, "/ssh-keys/"+escape(id), nil, nil, nil)
	return err
}

// ─── Environments ───────────────────────────────────────────────────────────

// Environment is a workspace environment.
type Environment struct {
	ID                 string   `json:"id"`
	Name               string   `json:"name"`
	IsDefault          bool     `json:"is_default"`
	CreatedAt          string   `json:"created_at"`
	UpdatedAt          string   `json:"updated_at"`
	MonthlyBudgetUSD   *float64 `json:"monthly_budget_usd"`
	MonthToDateUSD     *float64 `json:"month_to_date_usd"`
	BudgetRemainingUSD *float64 `json:"budget_remaining_usd"`
}

func (c *Client) ListEnvironments(ctx context.Context) ([]Environment, error) {
	var out []Environment
	_, err := c.Do(ctx, http.MethodGet, "/environments", nil, nil, &out)
	return out, err
}

func (c *Client) GetEnvironment(ctx context.Context, id string) (*Environment, error) {
	var out Environment
	if _, err := c.Do(ctx, http.MethodGet, "/environments/"+escape(id), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CurrentEnvironment is the environment the API key belongs to, the only one it can act in.
// The API answers 404 for every other environment of the workspace, so the key's own is the one
// that reads. The answer is cached for the life of the client.
func (c *Client) CurrentEnvironment(ctx context.Context) (*Environment, error) {
	c.envMu.Lock()
	defer c.envMu.Unlock()
	if c.currentEnv != nil {
		return c.currentEnv, nil
	}
	envs, err := c.ListEnvironments(ctx)
	if err != nil {
		return nil, err
	}
	// The default environment first: most keys belong to it.
	sort.SliceStable(envs, func(i, j int) bool { return envs[i].IsDefault && !envs[j].IsDefault })
	for _, e := range envs {
		env, err := c.GetEnvironment(ctx, e.ID)
		if IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		c.currentEnv = env
		return env, nil
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Code: "not_found", Message: "no environment of the workspace answers for this API key"}
}

// Secret is the name of a secret set in the environment; values never leave the dashboard.
type Secret struct {
	Key       string `json:"key"`
	Sensitive bool   `json:"sensitive"`
	UpdatedAt string `json:"updated_at"`
}

func (c *Client) ListSecrets(ctx context.Context) ([]Secret, error) {
	var out []Secret
	_, err := c.Do(ctx, http.MethodGet, "/secrets", nil, nil, &out)
	return out, err
}

// ─── Firewall rules ─────────────────────────────────────────────────────────

// FirewallRule opens a port or range on the machines of an environment.
type FirewallRule struct {
	ID          string   `json:"id"`
	Protocol    string   `json:"protocol"`
	PortFrom    int64    `json:"port_from"`
	PortTo      int64    `json:"port_to"`
	Sources     []string `json:"sources"`
	Description *string  `json:"description"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
}

// FirewallRuleInput is the POST and PATCH body.
type FirewallRuleInput struct {
	Protocol    string   `json:"protocol"`
	PortFrom    int64    `json:"port_from"`
	PortTo      int64    `json:"port_to"`
	Sources     []string `json:"sources"`
	Description *string  `json:"description"`
}

type firewallList struct {
	Rules []FirewallRule `json:"rules"`
}

func firewallPath(envID string) string { return "/environments/" + escape(envID) + "/firewall" }

func (c *Client) ListFirewallRules(ctx context.Context, envID string) ([]FirewallRule, error) {
	var out firewallList
	_, err := c.Do(ctx, http.MethodGet, firewallPath(envID), nil, nil, &out)
	return out.Rules, err
}

func (c *Client) GetFirewallRule(ctx context.Context, envID, ruleID string) (*FirewallRule, error) {
	rules, err := c.ListFirewallRules(ctx, envID)
	if err != nil {
		return nil, err
	}
	for i := range rules {
		if rules[i].ID == ruleID {
			return &rules[i], nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Code: "not_found", Message: "Firewall rule not found"}
}

func (c *Client) CreateFirewallRule(ctx context.Context, envID string, in FirewallRuleInput) (*FirewallRule, error) {
	var out FirewallRule
	if _, err := c.Do(ctx, http.MethodPost, firewallPath(envID), nil, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateFirewallRule(ctx context.Context, envID, ruleID string, in FirewallRuleInput) (*FirewallRule, error) {
	var out FirewallRule
	if _, err := c.Do(ctx, http.MethodPatch, firewallPath(envID)+"/"+escape(ruleID), nil, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteFirewallRule(ctx context.Context, envID, ruleID string) error {
	_, err := c.Do(ctx, http.MethodDelete, firewallPath(envID)+"/"+escape(ruleID), nil, nil, nil)
	return err
}

// ─── Storage volumes ────────────────────────────────────────────────────────

// Volume is a storage volume.
type Volume struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	SizeGB        int64   `json:"sizeGb"`
	Status        string  `json:"status"`
	Region        string  `json:"region"`
	DeploymentID  *string `json:"deploymentId"`
	EnvironmentID *string `json:"environmentId"`
	CreatedAt     string  `json:"createdAt"`
	UpdatedAt     string  `json:"updatedAt"`
}

func (c *Client) CreateVolume(ctx context.Context, name string, sizeGB int64, region string) (*Volume, error) {
	var out Volume
	body := map[string]any{"name": name, "size_gb": sizeGB, "region": region}
	if _, err := c.Do(ctx, http.MethodPost, "/storage", nil, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetVolume(ctx context.Context, id string) (*Volume, error) {
	var out Volume
	if _, err := c.Do(ctx, http.MethodGet, "/storage/"+escape(id), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ResizeVolume(ctx context.Context, id string, sizeGB int64) (*Volume, error) {
	var out Volume
	if _, err := c.Do(ctx, http.MethodPatch, "/storage/"+escape(id), nil, map[string]any{"size_gb": sizeGB}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteVolume(ctx context.Context, id string) error {
	_, err := c.Do(ctx, http.MethodDelete, "/storage/"+escape(id), nil, nil, nil)
	return err
}

// StorageRegion is a region a volume can be created in.
type StorageRegion struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (c *Client) ListStorageRegions(ctx context.Context) ([]StorageRegion, error) {
	var out []StorageRegion
	_, err := c.Do(ctx, http.MethodGet, "/storage/regions", nil, nil, &out)
	return out, err
}

// ─── Instances ──────────────────────────────────────────────────────────────

// Instance statuses as the API reports them.
const (
	StatusStarting   = "starting"
	StatusDeploying  = "deploying"
	StatusRunning    = "running"
	StatusError      = "error"
	StatusTerminated = "terminated"
)

// Instance is a machine.
type Instance struct {
	ID                  string   `json:"id"`
	Name                string   `json:"name"`
	Status              string   `json:"status"`
	GPUType             *string  `json:"gpu_type"`
	GPUCount            *int64   `json:"gpu_count"`
	CPUCores            *int64   `json:"cpu_cores"`
	Memory              *int64   `json:"memory"`
	Storage             *int64   `json:"storage"`
	Region              *string  `json:"region"`
	IP                  *string  `json:"ip"`
	OSImage             *string  `json:"os_image"`
	CostPerHour         *float64 `json:"cost_per_hour"`
	DeployedAt          *string  `json:"deployed_at"`
	CreatedAt           *string  `json:"created_at"`
	MaxRuntimeMinutes   *int64   `json:"max_runtime_minutes"`
	IdleShutdownMinutes *int64   `json:"idle_shutdown_minutes"`
	AutoStopAt          *string  `json:"auto_stop_at"`
	StopReason          *string  `json:"stop_reason"`
}

// EnvVar is one launch env value.
type EnvVar struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// InstanceCreate is the POST /instances body.
type InstanceCreate struct {
	Name                string   `json:"name"`
	GPUType             string   `json:"gpu_type,omitempty"`
	InstanceTypeID      string   `json:"instance_type_id,omitempty"`
	Region              string   `json:"region,omitempty"`
	GPUCount            *int64   `json:"gpu_count,omitempty"`
	CPUCores            *int64   `json:"cpu_cores,omitempty"`
	Memory              *int64   `json:"memory,omitempty"`
	Storage             *int64   `json:"storage,omitempty"`
	Template            string   `json:"template,omitempty"`
	SSHKeyID            string   `json:"ssh_key_id,omitempty"`
	StorageID           string   `json:"storage_id,omitempty"`
	EnvVars             []EnvVar `json:"env_vars,omitempty"`
	StartupCommands     []string `json:"startup_commands,omitempty"`
	LaunchScript        string   `json:"launch_script,omitempty"`
	MaxRuntimeMinutes   *int64   `json:"max_runtime_minutes,omitempty"`
	IdleShutdownMinutes *int64   `json:"idle_shutdown_minutes,omitempty"`
}

// InstanceStatus is the GET /instances/{id}/status answer.
type InstanceStatus struct {
	ID     string  `json:"id"`
	Status string  `json:"status"`
	IP     *string `json:"ip"`
}

func (c *Client) CreateInstance(ctx context.Context, in InstanceCreate) (*Instance, error) {
	var out Instance
	if _, err := c.Do(ctx, http.MethodPost, "/instances", nil, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetInstance(ctx context.Context, id string) (*Instance, error) {
	var out Instance
	if _, err := c.Do(ctx, http.MethodGet, "/instances/"+escape(id), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ListInstances(ctx context.Context) ([]Instance, error) {
	var out []Instance
	_, err := c.Do(ctx, http.MethodGet, "/instances", nil, nil, &out)
	return out, err
}

func (c *Client) GetInstanceStatus(ctx context.Context, id string) (*InstanceStatus, error) {
	var out InstanceStatus
	if _, err := c.Do(ctx, http.MethodGet, "/instances/"+escape(id)+"/status", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateInstanceAutoStop changes max_runtime_minutes and idle_shutdown_minutes; a nil value
// sent as JSON null removes that limit.
func (c *Client) UpdateInstanceAutoStop(ctx context.Context, id string, maxRuntime, idleShutdown *int64) (*Instance, error) {
	var out Instance
	body := map[string]any{"max_runtime_minutes": maxRuntime, "idle_shutdown_minutes": idleShutdown}
	if _, err := c.Do(ctx, http.MethodPatch, "/instances/"+escape(id), nil, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteInstance(ctx context.Context, id string) error {
	_, err := c.Do(ctx, http.MethodDelete, "/instances/"+escape(id), nil, nil, nil)
	return err
}

// InstanceType is a launchable option with its live price.
type InstanceType struct {
	ID             string  `json:"id"`
	GPUType        string  `json:"gpu_type"`
	GPUCount       int64   `json:"gpu_count"`
	CPUCores       int64   `json:"cpu_cores"`
	MemoryGB       float64 `json:"memory_gb"`
	StorageGB      float64 `json:"storage_gb"`
	Region         string  `json:"region"`
	DeploymentType string  `json:"deployment_type"`
	HourlyRate     float64 `json:"hourly_rate"`
}

// InstanceTypeFilter narrows ListInstanceTypes on the server.
type InstanceTypeFilter struct {
	GPUType  string
	Region   string
	GPUCount int64
}

func (c *Client) ListInstanceTypes(ctx context.Context, f InstanceTypeFilter) ([]InstanceType, error) {
	q := url.Values{}
	if f.GPUType != "" {
		q.Set("gpu_type", f.GPUType)
	}
	if f.Region != "" {
		q.Set("region", f.Region)
	}
	if f.GPUCount > 0 {
		q.Set("gpu_count", strconv.FormatInt(f.GPUCount, 10))
	}
	var out []InstanceType
	_, err := c.Do(ctx, http.MethodGet, "/instances/types", q, nil, &out)
	return out, err
}

// ─── Instance links ─────────────────────────────────────────────────────────

// InstanceLink is an HTTPS link to a port of an instance.
type InstanceLink struct {
	ID        string   `json:"id"`
	Port      int64    `json:"port"`
	Access    string   `json:"access"`
	Sources   []string `json:"sources"`
	URL       string   `json:"url"`
	CreatedAt string   `json:"created_at"`
	Warning   *string  `json:"warning"`
}

// InstanceLinkInput is the POST and PATCH body.
type InstanceLinkInput struct {
	Port    int64    `json:"port,omitempty"`
	Access  string   `json:"access"`
	Sources []string `json:"sources"`
}

func linksPath(instanceID string) string { return "/instances/" + escape(instanceID) + "/links" }

func (c *Client) ListInstanceLinks(ctx context.Context, instanceID string) ([]InstanceLink, error) {
	var out []InstanceLink
	_, err := c.Do(ctx, http.MethodGet, linksPath(instanceID), nil, nil, &out)
	return out, err
}

func (c *Client) GetInstanceLink(ctx context.Context, instanceID, linkID string) (*InstanceLink, error) {
	links, err := c.ListInstanceLinks(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	for i := range links {
		if links[i].ID == linkID {
			return &links[i], nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Code: "not_found", Message: "Link not found"}
}

// CreateInstanceLink adds a link; the returned Meta carries any warning.
func (c *Client) CreateInstanceLink(ctx context.Context, instanceID string, in InstanceLinkInput) (*InstanceLink, *Meta, error) {
	var out InstanceLink
	meta, err := c.Do(ctx, http.MethodPost, linksPath(instanceID), nil, in, &out)
	if err != nil {
		return nil, nil, err
	}
	return &out, meta, nil
}

func (c *Client) UpdateInstanceLink(ctx context.Context, instanceID, linkID string, in InstanceLinkInput) (*InstanceLink, *Meta, error) {
	var out InstanceLink
	in.Port = 0
	meta, err := c.Do(ctx, http.MethodPatch, linksPath(instanceID)+"/"+escape(linkID), nil, in, &out)
	if err != nil {
		return nil, nil, err
	}
	return &out, meta, nil
}

func (c *Client) DeleteInstanceLink(ctx context.Context, instanceID, linkID string) error {
	_, err := c.Do(ctx, http.MethodDelete, linksPath(instanceID)+"/"+escape(linkID), nil, nil, nil)
	return err
}

// ─── Schedules ──────────────────────────────────────────────────────────────

// Schedule starts an instance or a job later, once or on a cron.
type Schedule struct {
	ID                string          `json:"id"`
	Name              string          `json:"name"`
	Kind              string          `json:"kind"`
	EnvironmentID     string          `json:"environment_id"`
	Spec              json.RawMessage `json:"spec"`
	MaxRuntimeMinutes int64           `json:"max_runtime_minutes"`
	RunAt             *string         `json:"run_at"`
	Cron              *string         `json:"cron"`
	Timezone          string          `json:"timezone"`
	Overlap           string          `json:"overlap"`
	Enabled           bool            `json:"enabled"`
	NextRunAt         *string         `json:"next_run_at"`
	LastRunAt         *string         `json:"last_run_at"`
	LastStatus        *string         `json:"last_status"`
	LastError         *string         `json:"last_error"`
	RunCount          int64           `json:"run_count"`
	CreatedAt         string          `json:"created_at"`
}

// ScheduleInput is the POST body, and a PATCH body with only the changed fields set.
type ScheduleInput struct {
	Kind     string          `json:"kind,omitempty"`
	Name     *string         `json:"name,omitempty"`
	Spec     json.RawMessage `json:"spec,omitempty"`
	RunAt    *string         `json:"run_at,omitempty"`
	Cron     *string         `json:"cron,omitempty"`
	Timezone *string         `json:"timezone,omitempty"`
	Overlap  *string         `json:"overlap,omitempty"`
	Enabled  *bool           `json:"enabled,omitempty"`
}

func (c *Client) CreateSchedule(ctx context.Context, in ScheduleInput) (*Schedule, error) {
	var out Schedule
	if _, err := c.Do(ctx, http.MethodPost, "/schedules", nil, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetSchedule(ctx context.Context, id string) (*Schedule, error) {
	var out Schedule
	if _, err := c.Do(ctx, http.MethodGet, "/schedules/"+escape(id), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateSchedule(ctx context.Context, id string, in ScheduleInput) (*Schedule, error) {
	var out Schedule
	if _, err := c.Do(ctx, http.MethodPatch, "/schedules/"+escape(id), nil, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteSchedule(ctx context.Context, id string) error {
	_, err := c.Do(ctx, http.MethodDelete, "/schedules/"+escape(id), nil, nil, nil)
	return err
}

// ─── Templates ──────────────────────────────────────────────────────────────

// Template is a launch preset.
type Template struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Description     *string  `json:"description"`
	Category        *string  `json:"category"`
	DockerImage     *string  `json:"docker_image"`
	CPUCores        *int64   `json:"cpu_cores"`
	Memory          *int64   `json:"memory"`
	Storage         *int64   `json:"storage"`
	GPUType         *string  `json:"gpu_type"`
	GPUCount        *int64   `json:"gpu_count"`
	EnvVars         []EnvVar `json:"env_vars"`
	StartupCommands []string `json:"startup_commands"`
}

// ListTemplates reads every page (100 a page) matching search and category.
func (c *Client) ListTemplates(ctx context.Context, search, category string) ([]Template, error) {
	var all []Template
	for page := 1; page <= 100; page++ {
		q := url.Values{"page": {strconv.Itoa(page)}, "page_size": {"100"}, "sort_by": {"name"}, "sort_dir": {"asc"}}
		if search != "" {
			q.Set("search", search)
		}
		if category != "" {
			q.Set("category", category)
		}
		var out []Template
		meta, err := c.Do(ctx, http.MethodGet, "/templates", q, nil, &out)
		if err != nil {
			return nil, err
		}
		all = append(all, out...)
		if meta == nil || !meta.HasMore || len(out) == 0 {
			break
		}
	}
	return all, nil
}
