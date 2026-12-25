// Package client talks to the "spaces" API of Proxmox Fleet.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ErrNotFound means the object is gone AND the space itself still answers.
var ErrNotFound = errors.New("not found")

// APIError is an error answered by the API. Branch on Code, never on Message.
type APIError struct {
	Status     int
	Code       string           `json:"code"`
	Message    string           `json:"message"`
	Detail     string           `json:"detail"`
	Quota      string           `json:"quota"`
	Used       *int64           `json:"used"`
	Limit      *int64           `json:"limit"`
	Requested  *int64           `json:"requested"`
	Details    []map[string]any `json:"details"`
	retryAfter time.Duration
}

func (e *APIError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "HTTP %d", e.Status)
	if e.Code != "" {
		fmt.Fprintf(&b, " %s", e.Code)
	}
	if e.Message != "" {
		fmt.Fprintf(&b, ": %s", e.Message)
	}
	if e.Detail != "" {
		fmt.Fprintf(&b, " (%s)", e.Detail)
	}
	if e.Quota != "" && e.Used != nil && e.Limit != nil && e.Requested != nil {
		fmt.Fprintf(&b, " [%s: used %d, limit %d, requested %d]", e.Quota, *e.Used, *e.Limit, *e.Requested)
	}
	for _, d := range e.Details {
		fmt.Fprintf(&b, "\n  - %v: %v", d["loc"], d["msg"])
	}
	return b.String()
}

// OperationError is an accepted write that failed afterwards.
type OperationError struct{ Op Operation }

func (e *OperationError) Error() string {
	code, msg := "unknown", "no reason given"
	if e.Op.Error != nil {
		code, msg = e.Op.Error.Code, e.Op.Error.Message
	}
	return fmt.Sprintf("operation %s (%s) failed at step %q: %s: %s", e.Op.ID, e.Op.Kind, e.Op.Step, code, msg)
}

type Client struct {
	base         string
	token        string
	space        string
	userAgent    string
	http         *http.Client
	Timeout      time.Duration // longest wait for one operation, or for a busy object
	PollInterval time.Duration
}

// New builds a client. endpoint is the base address, ".../api/v1/spaces".
func New(endpoint, token, space, userAgent string) *Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 5 * time.Minute // the server hashes an uploaded image before it answers
	return &Client{
		base:      strings.TrimRight(endpoint, "/"),
		token:     token,
		space:     space,
		userAgent: userAgent,
		// A redirect is never followed: it could carry a write elsewhere.
		http: &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		Timeout:      30 * time.Minute,
		PollInterval: 2 * time.Second,
	}
}

func (c *Client) path(parts ...string) string {
	p := "/" + url.PathEscape(c.space)
	for _, s := range parts {
		p += "/" + url.PathEscape(s)
	}
	return p
}

func (c *Client) once(ctx context.Context, method, path string, header http.Header, body io.Reader, size int64, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	if size >= 0 {
		req.ContentLength = size
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)

	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return err
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		e := &APIError{}
		var env struct {
			Error *APIError `json:"error"`
		}
		if json.Unmarshal(raw, &env) == nil && env.Error != nil {
			e = env.Error
		}
		e.Status = res.StatusCode
		if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && s >= 0 {
			e.retryAfter = time.Duration(s) * time.Second
		}
		return e
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%s %s: unreadable answer: %w", method, path, err)
	}
	return nil
}

// retryable says whether waiting can help. A transport error is retried only
// when repeating the request is harmless.
func retryable(err error, safe bool) bool {
	var e *APIError
	if !errors.As(err, &e) {
		return safe
	}
	switch e.Status {
	case http.StatusTooManyRequests:
		return true
	case http.StatusConflict:
		return e.Code == "operation_in_progress" || e.Code == "vm_locked" || e.Code == "image_not_ready"
	case http.StatusServiceUnavailable:
		return e.Code == "platform_unavailable" || e.Code == "image_store_unavailable" || safe
	case http.StatusBadGateway, http.StatusGatewayTimeout:
		return safe
	}
	return false
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *Client) call(ctx context.Context, method, path string, header http.Header, in, out any, safe bool) error {
	var payload []byte
	if in != nil {
		var err error
		if payload, err = json.Marshal(in); err != nil {
			return err
		}
	}
	h := http.Header{}
	for k, v := range header {
		h[k] = v
	}
	if payload != nil {
		h.Set("Content-Type", "application/json")
	}
	deadline := time.Now().Add(c.Timeout)
	// Transport failures get a short budget: a closed VPN must not hang for the whole timeout.
	transportLeft := 5
	for wait := c.PollInterval; ; wait = min(wait*2, 30*time.Second) {
		var body io.Reader
		size := int64(-1)
		if payload != nil {
			body, size = bytes.NewReader(payload), int64(len(payload))
		}
		err := c.once(ctx, method, path, h, body, size, out)
		if err == nil || ctx.Err() != nil || !retryable(err, safe) {
			return err
		}
		pause := wait
		var e *APIError
		if errors.As(err, &e) {
			pause = max(pause, e.retryAfter)
		} else if transportLeft--; transportLeft <= 0 {
			return err
		}
		if time.Now().Add(pause).After(deadline) {
			return fmt.Errorf("gave up after %s: %w", c.Timeout, err)
		}
		if serr := sleep(ctx, pause); serr != nil {
			return serr
		}
	}
}

func isStatus(err error, status int) bool {
	var e *APIError
	return errors.As(err, &e) && e.Status == status
}

// HasCode says whether err carries this API error code.
func HasCode(err error, code string) bool {
	var e *APIError
	return errors.As(err, &e) && e.Code == code
}

// missing turns a 404 into ErrNotFound only when the space still answers.
//
// The API answers 404 to every caller outside the VPN. Without this check,
// a plan run with the VPN down would conclude that every VM was deleted.
func (c *Client) missing(ctx context.Context, err error) error {
	if !isStatus(err, http.StatusNotFound) {
		return err
	}
	if _, serr := c.GetSpace(ctx); serr != nil {
		return serr
	}
	return ErrNotFound
}

func (c *Client) GetSpace(ctx context.Context) (*Space, error) {
	var s Space
	err := c.call(ctx, http.MethodGet, c.path(), nil, nil, &s, true)
	if isStatus(err, http.StatusNotFound) {
		return nil, fmt.Errorf("space %q does not answer at %s: check the VPN (the API answers 404 from anywhere else), the endpoint and the space id: %w", c.space, c.base, err)
	}
	if isStatus(err, http.StatusUnauthorized) {
		return nil, fmt.Errorf("the token is missing, expired or revoked: %w", err)
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// Wait polls an operation until it is done.
func (c *Client) Wait(ctx context.Context, op *Operation) error {
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	cur := *op
	for {
		switch cur.State {
		case "done":
			return nil
		case "failed":
			return &OperationError{Op: cur}
		}
		if err := sleep(ctx, c.PollInterval); err != nil {
			return fmt.Errorf("stopped waiting for operation %s (%s, step %q), it may still be running: %w", cur.ID, cur.Kind, cur.Step, err)
		}
		var next Operation
		if err := c.call(ctx, http.MethodGet, c.path("operations", op.ID), nil, nil, &next, true); err != nil {
			return fmt.Errorf("following operation %s: %w", op.ID, err)
		}
		cur = next
	}
}

func (c *Client) write(ctx context.Context, method, path string, in any) error {
	var op Operation
	if err := c.call(ctx, method, path, nil, in, &op, false); err != nil {
		return err
	}
	return c.Wait(ctx, &op)
}

// --- images ---

func (c *Client) CreateImage(ctx context.Context, in ImageCreate) (*Image, error) {
	var out Image
	if err := c.call(ctx, http.MethodPost, c.path("images"), nil, in, &out, false); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetImage(ctx context.Context, id string) (*Image, error) {
	var out Image
	if err := c.call(ctx, http.MethodGet, c.path("images", id), nil, nil, &out, true); err != nil {
		return nil, c.missing(ctx, err)
	}
	return &out, nil
}

// UploadImage sends the file and waits until the image is stored.
func (c *Client) UploadImage(ctx context.Context, id, file string) error {
	deadline := time.Now().Add(c.Timeout)
	for {
		op, err := c.uploadOnce(ctx, id, file)
		if err == nil {
			return c.Wait(ctx, op)
		}
		// Only one upload runs at a time in a space: wait for its turn.
		if !isStatus(err, http.StatusTooManyRequests) {
			return err
		}
		var e *APIError
		errors.As(err, &e)
		pause := max(5*c.PollInterval, e.retryAfter)
		if time.Now().Add(pause).After(deadline) {
			return fmt.Errorf("gave up after %s: %w", c.Timeout, err)
		}
		if err := sleep(ctx, pause); err != nil {
			return err
		}
	}
}

func (c *Client) uploadOnce(ctx context.Context, id, file string) (*Operation, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	var op Operation
	h := http.Header{"Content-Type": {"application/octet-stream"}}
	if err := c.once(ctx, http.MethodPut, c.path("images", id, "content"), h, f, st.Size(), &op); err != nil {
		return nil, err
	}
	return &op, nil
}

func (c *Client) DeleteImage(ctx context.Context, id string) error {
	return c.missing(ctx, c.write(ctx, http.MethodDelete, c.path("images", id), nil))
}

// --- VMs ---

// CreateVM returns as soon as the creation is accepted: the id of the VM is
// already known, so the caller can record it before waiting.
func (c *Client) CreateVM(ctx context.Context, in VMCreate) (*Operation, error) {
	// One key for all the retries of this call: a lost answer never makes a second VM.
	h := http.Header{"Idempotency-Key": {uuid.NewString()}}
	var op Operation
	if err := c.call(ctx, http.MethodPost, c.path("vms"), h, in, &op, true); err != nil {
		return nil, err
	}
	if op.VM == nil || *op.VM == "" {
		return nil, fmt.Errorf("operation %s names no VM", op.ID)
	}
	return &op, nil
}

func (c *Client) GetVM(ctx context.Context, id string) (*VM, error) {
	var out VM
	if err := c.call(ctx, http.MethodGet, c.path("vms", id), nil, nil, &out, true); err != nil {
		return nil, c.missing(ctx, err)
	}
	return &out, nil
}

func (c *Client) UpdateVM(ctx context.Context, id string, p Patch) error {
	return c.write(ctx, http.MethodPatch, c.path("vms", id), p)
}

func (c *Client) DeleteVM(ctx context.Context, id string) error {
	return c.missing(ctx, c.write(ctx, http.MethodDelete, c.path("vms", id), nil))
}

func (c *Client) Power(ctx context.Context, id, action string) error {
	return c.write(ctx, http.MethodPost, c.path("vms", id, "power"), map[string]string{"action": action})
}

// WaitPower waits until the VM is really in this power state: "shutdown" only
// asks the system, which may take its time or never answer.
func (c *Client) WaitPower(ctx context.Context, id, want string, limit time.Duration) error {
	for deadline := time.Now().Add(limit); ; {
		vm, err := c.GetVM(ctx, id)
		if err != nil {
			return err
		}
		if vm.Power == want {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("VM %s is still %q after %s, expected %q", id, vm.Power, limit, want)
		}
		if err := sleep(ctx, c.PollInterval); err != nil {
			return err
		}
	}
}

func (c *Client) AddDisk(ctx context.Context, id string, d DiskCreate) error {
	return c.write(ctx, http.MethodPost, c.path("vms", id, "disks"), d)
}

func (c *Client) ResizeDisk(ctx context.Context, id, disk string, gib int64) error {
	return c.write(ctx, http.MethodPatch, c.path("vms", id, "disks", disk), map[string]int64{"size_gib": gib})
}

func (c *Client) DeleteDisk(ctx context.Context, id, disk string) error {
	return c.missing(ctx, c.write(ctx, http.MethodDelete, c.path("vms", id, "disks", disk), nil))
}

func (c *Client) AddNIC(ctx context.Context, id string, n NICCreate) error {
	return c.write(ctx, http.MethodPost, c.path("vms", id, "nics"), n)
}

func (c *Client) UpdateNIC(ctx context.Context, id, nic string, p Patch) error {
	return c.write(ctx, http.MethodPatch, c.path("vms", id, "nics", nic), p)
}

func (c *Client) DeleteNIC(ctx context.Context, id, nic string) error {
	return c.missing(ctx, c.write(ctx, http.MethodDelete, c.path("vms", id, "nics", nic), nil))
}

func (c *Client) SetCDROM(ctx context.Context, id string, image *string) error {
	return c.write(ctx, http.MethodPut, c.path("vms", id, "cdrom"), map[string]*string{"image": image})
}

func (c *Client) SetCloudInit(ctx context.Context, id string, ci CloudInit) error {
	return c.write(ctx, http.MethodPut, c.path("vms", id, "cloud-init"), ci)
}

func (c *Client) DeleteCloudInit(ctx context.Context, id string) error {
	return c.missing(ctx, c.write(ctx, http.MethodDelete, c.path("vms", id, "cloud-init"), nil))
}
