// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aeonmindai/terraform-provider-runcrate/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

func TestMain(m *testing.M) {
	if os.Getenv("TF_ACC") == "" {
		// The fake API answers at once: poll it quickly.
		instancePollInterval = 5 * time.Millisecond
	}
	os.Exit(m.Run())
}

var protoV6ProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"runcrate": providerserver.NewProtocol6WithError(New("test")()),
}

// fakeAPI is an in-memory Runcrate v1 API, close enough to the real one for the provider's
// unit tests: the same paths, envelope, statuses and validation the provider relies on.
type fakeAPI struct {
	t   *testing.T
	srv *httptest.Server

	mu sync.Mutex
	// apiKey: act as an API key (environments can't be created or deleted).
	apiKey     bool
	currentEnv string
	nextID     int
	sshKeys    []*client.SSHKey
	envs       map[string]*client.Environment
	rules      map[string][]*client.FirewallRule
	volumes    map[string]*client.Volume
	instances  map[string]*fakeInstance
	links      map[string][]*client.InstanceLink
	schedules  map[string]*client.Schedule
	// failures are injected answers, keyed "METHOD /path-prefix", used once each.
	failures map[string]fakeFailure
	// pollsToRun is how many status reads a new instance answers "starting" before it runs.
	pollsToRun int
	// launchFails makes a new instance end in "error" instead of running.
	launchFails bool
	// lastInstanceBody is the last POST /instances body.
	lastInstanceBody map[string]any
	// lastQuery is the query of the last GET /instances/types.
	lastQuery string
}

type fakeInstance struct {
	inst  client.Instance
	polls int
}

type fakeFailure struct {
	status        int
	code, message string
}

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	f := &fakeAPI{
		t:          t,
		currentEnv: "env-main",
		envs: map[string]*client.Environment{
			"env-main": {ID: "env-main", Name: "main", IsDefault: true, CreatedAt: "2026-10-01T00:00:00Z"},
		},
		rules:      map[string][]*client.FirewallRule{},
		volumes:    map[string]*client.Volume{},
		instances:  map[string]*fakeInstance{},
		links:      map[string][]*client.InstanceLink{},
		schedules:  map[string]*client.Schedule{},
		failures:   map[string]fakeFailure{},
		pollsToRun: 2,
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

// providerConfig is the provider block pointing at the fake.
func (f *fakeAPI) providerConfig() string {
	return fmt.Sprintf(`
provider "runcrate" {
  api_key  = "rc_live_unit_test"
  base_url = %q
}
`, f.srv.URL+"/api/v1")
}

func (f *fakeAPI) id(prefix string) string {
	f.nextID++
	return fmt.Sprintf("%s-%d", prefix, f.nextID)
}

// failNextPost makes the next POST under pathPrefix answer with an error.
func (f *fakeAPI) failNextPost(pathPrefix string, status int, code, message string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failures["POST "+pathPrefix] = fakeFailure{status, code, message}
}

func (f *fakeAPI) lock(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func reply(w http.ResponseWriter, status int, data any, meta map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	body := map[string]any{"data": data}
	if meta != nil {
		body["meta"] = meta
	}
	_ = json.NewEncoder(w).Encode(body)
}

func fail(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": code, "message": message}})
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer rc_live_unit_test" {
		fail(w, 401, "unauthorized", "Invalid or revoked API key")
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/api/v1")
	for key, failure := range f.failures {
		method, prefix, _ := strings.Cut(key, " ")
		if method == r.Method && strings.HasPrefix(p, prefix) {
			delete(f.failures, key)
			fail(w, failure.status, failure.code, failure.message)
			return
		}
	}
	var body map[string]any
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	seg := strings.Split(strings.Trim(p, "/"), "/")
	switch seg[0] {
	case "ssh-keys":
		f.sshKeyRoutes(w, r, seg, body)
	case "environments":
		f.environmentRoutes(w, r, seg, body)
	case "storage":
		f.storageRoutes(w, r, seg, body)
	case "instances":
		f.instanceRoutes(w, r, seg, body)
	case "schedules":
		f.scheduleRoutes(w, r, seg, body)
	case "templates":
		f.templateRoutes(w, r)
	default:
		fail(w, 404, "not_found", "Not found")
	}
}

// ─── SSH keys ───────────────────────────────────────────────────────────────

func (f *fakeAPI) sshKeyRoutes(w http.ResponseWriter, r *http.Request, seg []string, body map[string]any) {
	switch {
	case len(seg) == 1 && r.Method == http.MethodGet:
		out := []*client.SSHKey{}
		out = append(out, f.sshKeys...)
		reply(w, 200, out, nil)
	case len(seg) == 1 && r.Method == http.MethodPost:
		name, _ := body["name"].(string)
		key, _ := body["public_key"].(string)
		if name == "" || key == "" {
			fail(w, 400, "bad_request", "Missing required fields: name, public_key")
			return
		}
		for _, k := range f.sshKeys {
			if k.Name == name {
				fail(w, 409, "conflict", "An SSH key with this name or fingerprint already exists")
				return
			}
		}
		typ, _ := body["type"].(string)
		if typ == "" {
			typ = "RSA"
		}
		k := &client.SSHKey{ID: f.id("key"), Name: name, Type: typ, Fingerprint: "fp-" + name, CreatedAt: "2026-10-21T00:00:00Z"}
		f.sshKeys = append(f.sshKeys, k)
		reply(w, 201, k, nil)
	case len(seg) == 2 && r.Method == http.MethodDelete:
		f.sshKeys = removeWhere(f.sshKeys, func(k *client.SSHKey) bool { return k.ID == seg[1] })
		w.WriteHeader(204)
	default:
		fail(w, 405, "method_not_allowed", "Method not allowed")
	}
}

func removeWhere[T any](list []T, match func(T) bool) []T {
	out := list[:0]
	for _, v := range list {
		if !match(v) {
			out = append(out, v)
		}
	}
	return out
}

// ─── Environments and firewall ──────────────────────────────────────────────

func (f *fakeAPI) environmentRoutes(w http.ResponseWriter, r *http.Request, seg []string, body map[string]any) {
	if len(seg) == 1 {
		switch r.Method {
		case http.MethodGet:
			out := []*client.Environment{}
			for _, e := range f.envs {
				out = append(out, e)
			}
			reply(w, 200, out, nil)
		case http.MethodPost:
			if f.apiKey {
				fail(w, 403, "forbidden", "API keys cannot create environments. Sign in with `runcrate login` or use the dashboard.")
				return
			}
			name, _ := body["name"].(string)
			if !environmentNameRE.MatchString(name) {
				fail(w, 422, "validation_error", "Invalid environment name.")
				return
			}
			for _, e := range f.envs {
				if e.Name == name {
					fail(w, 409, "conflict", "An environment with that name already exists")
					return
				}
			}
			e := &client.Environment{ID: f.id("env"), Name: name, CreatedAt: "2026-10-21T00:00:00Z"}
			f.envs[e.ID] = e
			reply(w, 201, e, nil)
		default:
			fail(w, 405, "method_not_allowed", "Method not allowed")
		}
		return
	}
	envID := seg[1]
	if envID == "current" && len(seg) > 2 {
		envID = f.currentEnv
	}
	env, ok := f.envs[envID]
	if !ok {
		fail(w, 404, "not_found", "Environment not found")
		return
	}
	if len(seg) == 2 {
		switch r.Method {
		case http.MethodGet:
			reply(w, 200, env, nil)
		case http.MethodPatch:
			if name, ok := body["name"].(string); ok {
				env.Name = name
			}
			reply(w, 200, env, nil)
		case http.MethodDelete:
			if env.IsDefault {
				fail(w, 400, "bad_request", "Cannot delete the default environment.")
				return
			}
			delete(f.envs, envID)
			w.WriteHeader(204)
		}
		return
	}
	f.firewallRoutes(w, r, envID, seg[3:], body)
}

func (f *fakeAPI) firewallRoutes(w http.ResponseWriter, r *http.Request, envID string, seg []string, body map[string]any) {
	parse := func(base *client.FirewallRule) (*client.FirewallRule, bool) {
		rule := &client.FirewallRule{}
		if base != nil {
			*rule = *base
		}
		if p, ok := body["protocol"].(string); ok {
			rule.Protocol = p
		}
		if v, ok := body["port_from"].(float64); ok {
			rule.PortFrom, rule.PortTo = int64(v), int64(v)
		}
		if v, ok := body["port_to"].(float64); ok {
			rule.PortTo = int64(v)
		}
		if raw, ok := body["sources"].([]any); ok {
			var in []string
			for _, s := range raw {
				str, _ := s.(string)
				in = append(in, str)
			}
			norm, err := normalizeSources(in)
			if err != nil {
				fail(w, 422, "validation_error", err.Error())
				return nil, false
			}
			rule.Sources = norm
		}
		if d, ok := body["description"]; ok {
			if s, _ := d.(string); s != "" {
				rule.Description = &s
			} else {
				rule.Description = nil
			}
		}
		if rule.PortFrom < 1 || rule.PortTo < rule.PortFrom {
			fail(w, 422, "validation_error", "port_to must be at least port_from")
			return nil, false
		}
		return rule, true
	}
	if len(seg) == 0 {
		switch r.Method {
		case http.MethodGet:
			out := []*client.FirewallRule{}
			out = append(out, f.rules[envID]...)
			reply(w, 200, map[string]any{"rules": out, "system": []any{}, "version": 1}, nil)
		case http.MethodPost:
			rule, ok := parse(nil)
			if !ok {
				return
			}
			rule.ID = f.id("rule")
			rule.CreatedAt = "2026-10-21T00:00:00Z"
			f.rules[envID] = append(f.rules[envID], rule)
			reply(w, 201, rule, nil)
		}
		return
	}
	for i, rule := range f.rules[envID] {
		if rule.ID != seg[0] {
			continue
		}
		switch r.Method {
		case http.MethodPatch:
			updated, ok := parse(rule)
			if !ok {
				return
			}
			f.rules[envID][i] = updated
			reply(w, 200, updated, nil)
		case http.MethodDelete:
			f.rules[envID] = append(f.rules[envID][:i], f.rules[envID][i+1:]...)
			w.WriteHeader(204)
		}
		return
	}
	fail(w, 404, "not_found", "Firewall rule not found")
}

// ─── Storage ────────────────────────────────────────────────────────────────

func (f *fakeAPI) storageRoutes(w http.ResponseWriter, r *http.Request, seg []string, body map[string]any) {
	switch {
	case len(seg) == 2 && seg[1] == "regions":
		reply(w, 200, []map[string]string{{"id": "137", "name": "us-east-1", "provider": "internal"}, {"id": "24", "name": "eu-west-1", "provider": "internal"}}, nil)
	case len(seg) == 1 && r.Method == http.MethodPost:
		name, _ := body["name"].(string)
		size, _ := body["size_gb"].(float64)
		region, _ := body["region"].(string)
		if size < 10 || size > 10000 {
			fail(w, 400, "bad_request", "size_gb must be between 10 and 10000")
			return
		}
		env := f.currentEnv
		v := &client.Volume{ID: f.id("vol"), Name: name, SizeGB: int64(size), Status: "active", Region: region, EnvironmentID: &env, CreatedAt: "2026-10-21T00:00:00Z"}
		f.volumes[v.ID] = v
		reply(w, 201, v, nil)
	case len(seg) == 2:
		v, ok := f.volumes[seg[1]]
		if !ok {
			fail(w, 404, "not_found", "Storage volume not found")
			return
		}
		switch r.Method {
		case http.MethodGet:
			reply(w, 200, v, nil)
		case http.MethodPatch:
			size, _ := body["size_gb"].(float64)
			if int64(size) <= v.SizeGB {
				fail(w, 400, "bad_request", fmt.Sprintf("New size must be larger than current size (%d GB)", v.SizeGB))
				return
			}
			v.SizeGB = int64(size)
			reply(w, 200, v, nil)
		case http.MethodDelete:
			delete(f.volumes, v.ID)
			reply(w, 200, map[string]any{"message": "Storage volume deleted successfully", "refund_amount": 0}, nil)
		}
	default:
		fail(w, 405, "method_not_allowed", "Method not allowed")
	}
}

// ─── Instances and links ────────────────────────────────────────────────────

func ptr[T any](v T) *T { return &v }

func (f *fakeAPI) instanceRoutes(w http.ResponseWriter, r *http.Request, seg []string, body map[string]any) {
	if len(seg) == 2 && seg[1] == "types" {
		f.lastQuery = r.URL.RawQuery
		types := []client.InstanceType{
			{ID: "calm-a4000-1", GPUType: "A4000", GPUCount: 1, CPUCores: 8, MemoryGB: 32, StorageGB: 200, Region: "oslo-norway-1", DeploymentType: "vm", HourlyRate: 0.2},
			{ID: "bold-h100-1", GPUType: "H100", GPUCount: 1, CPUCores: 26, MemoryGB: 200, StorageGB: 1000, Region: "us-east-5", DeploymentType: "vm", HourlyRate: 2.5},
		}
		out := []client.InstanceType{}
		for _, t := range types {
			if g := r.URL.Query().Get("gpu_type"); g != "" && !strings.EqualFold(g, t.GPUType) {
				continue
			}
			out = append(out, t)
		}
		reply(w, 200, out, map[string]any{"total": len(out)})
		return
	}
	if len(seg) == 1 {
		switch r.Method {
		case http.MethodGet:
			out := []client.Instance{}
			for _, fi := range f.instances {
				if fi.inst.Status != client.StatusTerminated {
					out = append(out, fi.inst)
				}
			}
			reply(w, 200, out, nil)
		case http.MethodPost:
			f.lastInstanceBody = body
			name, _ := body["name"].(string)
			if name == "" {
				fail(w, 400, "bad_request", "Missing required field: name")
				return
			}
			gpu, _ := body["gpu_type"].(string)
			if typeID, _ := body["instance_type_id"].(string); typeID != "" {
				gpu = "A4000"
			}
			inst := client.Instance{
				ID: f.id("inst"), Name: name, Status: client.StatusDeploying,
				GPUType: ptr(gpu), GPUCount: ptr(int64(1)), CPUCores: ptr(int64(8)), Memory: ptr(int64(32)), Storage: ptr(int64(200)),
				Region: ptr("Oslo, Norway"), CostPerHour: ptr(0.2), CreatedAt: ptr("2026-10-21T00:00:00Z"),
			}
			if v, ok := body["max_runtime_minutes"].(float64); ok {
				inst.MaxRuntimeMinutes = ptr(int64(v))
			}
			if v, ok := body["idle_shutdown_minutes"].(float64); ok {
				inst.IdleShutdownMinutes = ptr(int64(v))
			}
			f.instances[inst.ID] = &fakeInstance{inst: inst}
			reply(w, 201, inst, nil)
		}
		return
	}
	fi, ok := f.instances[seg[1]]
	if !ok {
		fail(w, 404, "not_found", "Instance not found")
		return
	}
	if len(seg) == 3 && seg[2] == "status" {
		if fi.inst.Status == client.StatusDeploying || fi.inst.Status == client.StatusStarting {
			fi.polls++
			switch {
			case f.launchFails:
				fi.inst.Status, fi.inst.StopReason = client.StatusError, ptr("failed")
			case fi.polls > f.pollsToRun:
				fi.inst.Status, fi.inst.IP, fi.inst.DeployedAt, fi.inst.OSImage = client.StatusRunning, ptr("203.0.113.7"), ptr("2026-10-21T00:01:00Z"), ptr("ubuntu-22.04")
			default:
				fi.inst.Status = client.StatusStarting
			}
		}
		reply(w, 200, map[string]any{"id": fi.inst.ID, "status": fi.inst.Status, "ip": fi.inst.IP}, nil)
		return
	}
	if len(seg) >= 3 && seg[2] == "links" {
		f.linkRoutes(w, r, fi, seg[3:], body)
		return
	}
	switch r.Method {
	case http.MethodGet:
		reply(w, 200, fi.inst, nil)
	case http.MethodPatch:
		if fi.inst.Status != client.StatusRunning && fi.inst.Status != client.StatusStarting {
			fail(w, 409, "NOT_RUNNING", "The instance is not starting or running")
			return
		}
		if v, ok := body["max_runtime_minutes"]; ok {
			if n, ok := v.(float64); ok {
				fi.inst.MaxRuntimeMinutes = ptr(int64(n))
			} else {
				fi.inst.MaxRuntimeMinutes = nil
			}
		}
		if v, ok := body["idle_shutdown_minutes"]; ok {
			if n, ok := v.(float64); ok {
				fi.inst.IdleShutdownMinutes = ptr(int64(n))
			} else {
				fi.inst.IdleShutdownMinutes = nil
			}
		}
		reply(w, 200, fi.inst, nil)
	case http.MethodDelete:
		fi.inst.Status, fi.inst.StopReason = client.StatusTerminated, ptr("user")
		delete(f.links, fi.inst.ID)
		w.WriteHeader(204)
	}
}

func (f *fakeAPI) linkRoutes(w http.ResponseWriter, r *http.Request, fi *fakeInstance, seg []string, body map[string]any) {
	id := fi.inst.ID
	apply := func(l *client.InstanceLink) bool {
		if a, ok := body["access"].(string); ok {
			l.Access = a
		}
		l.Sources = []string{}
		if raw, ok := body["sources"].([]any); ok {
			for _, s := range raw {
				str, _ := s.(string)
				c, err := normalizeCIDR(str)
				if err != nil {
					fail(w, 422, "validation_error", err.Error())
					return false
				}
				l.Sources = append(l.Sources, c)
			}
		}
		if l.Access != "ips" && len(l.Sources) > 0 {
			fail(w, 422, "validation_error", `sources apply only to access "ips"`)
			return false
		}
		return true
	}
	if len(seg) == 0 {
		switch r.Method {
		case http.MethodGet:
			out := []*client.InstanceLink{}
			out = append(out, f.links[id]...)
			reply(w, 200, out, nil)
		case http.MethodPost:
			portNum, _ := body["port"].(float64)
			port := int64(portNum)
			for _, l := range f.links[id] {
				if l.Port == port {
					fail(w, 409, "conflict", fmt.Sprintf("Port %d already has a link", port))
					return
				}
			}
			l := &client.InstanceLink{ID: f.id("link"), Port: port, Access: "workspace", CreatedAt: "2026-10-21T00:02:00Z",
				URL: fmt.Sprintf("https://%s-%d.links.example", id, port)}
			if !apply(l) {
				return
			}
			f.links[id] = append(f.links[id], l)
			reply(w, 201, l, map[string]any{"warning": "A firewall rule also opens this port"})
		}
		return
	}
	for i, l := range f.links[id] {
		if l.ID != seg[0] {
			continue
		}
		switch r.Method {
		case http.MethodPatch:
			if !apply(l) {
				return
			}
			reply(w, 200, l, nil)
		case http.MethodDelete:
			f.links[id] = append(f.links[id][:i], f.links[id][i+1:]...)
			w.WriteHeader(204)
		}
		return
	}
	fail(w, 404, "not_found", "Not found")
}

// ─── Schedules ──────────────────────────────────────────────────────────────

func (f *fakeAPI) scheduleRoutes(w http.ResponseWriter, r *http.Request, seg []string, body map[string]any) {
	retime := func(s *client.Schedule) bool {
		if v, ok := body["run_at"].(string); ok {
			at, err := time.Parse(time.RFC3339, v)
			if err != nil {
				fail(w, 422, "validation_error", "run_at must be an ISO 8601 time with its offset")
				return false
			}
			s.RunAt, s.Cron = ptr(at.UTC().Format("2006-01-02T15:04:05.000Z")), nil
		}
		if v, ok := body["cron"].(string); ok {
			s.Cron, s.RunAt = ptr(strings.Join(strings.Fields(v), " ")), nil
		}
		if v, ok := body["timezone"].(string); ok {
			s.Timezone = v
		}
		if v, ok := body["overlap"].(string); ok {
			s.Overlap = v
		}
		if v, ok := body["enabled"].(bool); ok {
			s.Enabled = v
		}
		if v, ok := body["name"].(string); ok {
			s.Name = v
		}
		if v, ok := body["spec"].(map[string]any); ok {
			mr, _ := v["max_runtime_minutes"].(float64)
			if s.Kind == "instance" && mr == 0 {
				fail(w, 422, "validation_error", "spec: max_runtime_minutes is required for a scheduled instance")
				return false
			}
			s.MaxRuntimeMinutes = int64(mr)
			delete(v, "env_vars")
			v["env_keys"] = []string{}
			s.Spec, _ = json.Marshal(v)
			if s.Name == "" {
				s.Name, _ = v["name"].(string)
			}
		}
		if s.Enabled {
			s.NextRunAt = ptr("2026-12-01T02:00:00.000Z")
		} else {
			s.NextRunAt = nil
		}
		return true
	}
	if len(seg) == 1 {
		if r.Method == http.MethodPost {
			kind, _ := body["kind"].(string)
			s := &client.Schedule{ID: f.id("sched"), Kind: kind, EnvironmentID: f.currentEnv, Timezone: "UTC", Overlap: "skip", Enabled: true, CreatedAt: "2026-10-21T00:00:00Z"}
			if !retime(s) {
				return
			}
			f.schedules[s.ID] = s
			reply(w, 201, s, nil)
			return
		}
		out := []*client.Schedule{}
		for _, s := range f.schedules {
			out = append(out, s)
		}
		reply(w, 200, out, nil)
		return
	}
	s, ok := f.schedules[seg[1]]
	if !ok {
		fail(w, 404, "not_found", "Schedule not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		reply(w, 200, s, nil)
	case http.MethodPatch:
		if !retime(s) {
			return
		}
		reply(w, 200, s, nil)
	case http.MethodDelete:
		delete(f.schedules, s.ID)
		reply(w, 200, map[string]any{"id": s.ID, "deleted": true}, nil)
	}
}

// ─── Templates ──────────────────────────────────────────────────────────────

func (f *fakeAPI) templateRoutes(w http.ResponseWriter, r *http.Request) {
	all := []client.Template{
		{ID: "tpl-1", Name: "Jupyter", Category: ptr("Notebooks"), DockerImage: ptr("jupyter/base"), StartupCommands: []string{"jupyter lab"}},
		{ID: "tpl-2", Name: "Llama server", Category: ptr("Model Runners"), DockerImage: ptr("vllm/vllm-openai:latest"),
			GPUType: ptr("A4000"), GPUCount: ptr(int64(1)), EnvVars: []client.EnvVar{{Key: "MODEL", Value: "llama"}, {Key: "HF_TOKEN", Value: "<user_provided>"}}},
	}
	var matched []client.Template
	for _, t := range all {
		if c := r.URL.Query().Get("category"); c != "" && (t.Category == nil || *t.Category != c) {
			continue
		}
		matched = append(matched, t)
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].Name < matched[j].Name })
	// One template a page, to exercise paging.
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 || page > len(matched) {
		reply(w, 200, []client.Template{}, map[string]any{"total": len(matched), "hasMore": false})
		return
	}
	reply(w, 200, []client.Template{matched[page-1]}, map[string]any{"total": len(matched), "hasMore": page < len(matched)})
}

// errRe matches text in a Terraform error, which wraps long lines.
func errRe(text string) *regexp.Regexp {
	parts := strings.Fields(text)
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	return regexp.MustCompile(strings.Join(parts, `\s+`))
}
