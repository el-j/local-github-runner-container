package driver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/el-j/run-zero/pkg/state"
)

// BridgeDriver proxies runner lifecycle requests over HTTP to the Host VM Bridge.
type BridgeDriver struct {
	baseURL string
	backend string
	token   string
	client  *http.Client
	store   *InstanceStore
}

// NewBridgeDriver creates a client that calls the Host VM Bridge server.
func NewBridgeDriver(baseURL, backend, token string, client *http.Client, store ...*InstanceStore) *BridgeDriver {
	if baseURL == "" {
		baseURL = "http://host.docker.internal:49504"
	}
	if backend == "" {
		backend = "orbstack"
	}
	if client == nil {
		client = &http.Client{Timeout: bridgeRequestTimeout}
	}
	var instStore *InstanceStore
	if len(store) > 0 {
		instStore = store[0]
	}
	return &BridgeDriver{
		baseURL: strings.TrimSuffix(baseURL, "/"),
		backend: strings.ToLower(strings.TrimSpace(backend)),
		token:   token,
		client:  client,
		store:   instStore,
	}
}

// Backend returns the target backend name.
func (b *BridgeDriver) Backend() string {
	return b.backend
}

// Supports reports whether the bridge backend can serve the target platform and arch.
func (b *BridgeDriver) Supports(platform, arch string) bool {
	p := strings.ToLower(strings.TrimSpace(platform))
	return p == "" || p == "linux"
}

// SupportedPlatforms returns the platforms supported by the bridge driver.
func (b *BridgeDriver) SupportedPlatforms() []string {
	return []string{"linux"}
}

// bridgeRequestTimeout bounds requests to the host bridge (a spawn waits for the
// VM to boot).
var bridgeRequestTimeout = 60 * time.Second

// newRequest builds a bridge request with the bearer token (when set) and, for
// a body, a JSON content type.
func (b *BridgeDriver) newRequest(ctx context.Context, method, url string, body []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if b.token != "" {
		req.Header.Set("Authorization", "Bearer "+b.token)
	}
	return req, nil
}

// SpawnRunner invokes POST /api/drivers/{backend}/spawn on the bridge.
func (b *BridgeDriver) SpawnRunner(ctx context.Context, spec RunnerSpec) (*state.RunnerInfo, error) {
	url := fmt.Sprintf("%s/api/drivers/%s/spawn", b.baseURL, b.backend)
	payload := map[string]any{
		"repo":         spec.Repo,
		"arch":         spec.Arch,
		"labels":       strings.Join(spec.Labels, ","),
		"runner_token": spec.Token,
		"name":         spec.Name,
		"extra_env":    spec.Env,
		"cpus":         spec.CPUs,
		"memory_mb":    spec.MemoryMB,
		"mounts":       spec.Mounts,
		"proxies":      spec.Proxies,
		"image_name":   spec.ImageName,
	}
	// The payload holds only strings, numbers, booleans and string maps, so
	// marshaling cannot fail.
	body, _ := json.Marshal(payload)

	req, err := b.newRequest(ctx, http.MethodPost, url, body)
	if err != nil {
		return nil, err
	}

	resp, err := b.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		var errBody struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&errBody)
		if errBody.Error != "" {
			return nil, fmt.Errorf("bridge spawn returned status %d: %s", resp.StatusCode, errBody.Error)
		}
		return nil, fmt.Errorf("bridge spawn returned status %d", resp.StatusCode)
	}

	var res struct {
		RunnerID string `json:"runner_id"`
		Error    string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, err
	}
	if res.Error != "" {
		return nil, fmt.Errorf("bridge spawn error: %s", res.Error)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	info := &state.RunnerInfo{
		ID:         res.RunnerID,
		Name:       spec.Name,
		Status:     "running",
		State:      "running",
		TargetRepo: spec.Repo,
		TargetArch: spec.Arch,
		Backend:    b.backend,
		CreatedAt:  &now,
	}
	if b.store != nil {
		b.store.Register(*info)
	}
	return info, nil
}
