// Package fakeapi is an in-memory copy of the "spaces" API, for the tests.
//
// Every request and every answer is checked against the real OpenAPI contract
// (openapi.json), and the rules the contract only describes (quotas, one
// operation at a time, what needs a stopped VM) are applied.
package fakeapi

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	"github.com/pb33f/libopenapi"
	validator "github.com/pb33f/libopenapi-validator"
)

//go:embed openapi.json
var contract []byte

const (
	Token = "pft_test"
	Space = "demo"
)

type M = map[string]any

type op struct {
	doc   M
	polls int // answers left before the end
	apply func() *M
}

type VM struct {
	Doc    M
	Create M // the creation request, as received
	Seeds  []M
	busy   bool
}

type API struct {
	mu             sync.Mutex
	srv            *httptest.Server
	v              validator.Validator
	n              int
	ops            map[string]*op
	VMs            map[string]*VM
	Images         map[string]M
	keys           map[string]string
	Contract       []string // breaches of the contract, by either side
	Calls          []string
	OutsideVPN     bool   // answers 404 to everything, as the real API does
	FailNext       string // the next operation of this kind fails
	DropOnce       bool   // the next VM creation is accepted, then its answer is lost
	BusyTimes      int    // the next writes answer 409 operation_in_progress
	IgnoreShutdown bool
	Limits         map[string]int
}

func New() *API {
	doc, err := libopenapi.NewDocument(contract)
	if err != nil {
		panic(err)
	}
	v, errs := validator.NewValidator(doc)
	if len(errs) > 0 {
		panic(errs[0])
	}
	a := &API{v: v, ops: map[string]*op{}, VMs: map[string]*VM{}, Images: map[string]M{}, keys: map[string]string{},
		Limits: map[string]int{"vms": 10, "vcpus": 16, "memory_mib": 49152, "disk_gib": 500, "images": 10, "images_gib": 50}}
	a.srv = httptest.NewServer(http.HandlerFunc(a.serve))
	return a
}

func (a *API) Close()           { a.srv.Close() }
func (a *API) Endpoint() string { return a.srv.URL + "/api/v1/spaces" }

// With runs f while no request is served.
func (a *API) With(f func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f()
}

type apiErr struct {
	status int
	code   string
	extra  M
}

func fail(status int, code string) *apiErr { return &apiErr{status: status, code: code} }

func (a *API) serve(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	raw, _ := io.ReadAll(r.Body)
	a.Calls = append(a.Calls, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/api/v1/spaces/"+Space))
	upload := strings.HasSuffix(r.URL.Path, "/content")
	if !a.OutsideVPN && !upload {
		r.Body = io.NopCloser(bytes.NewReader(raw))
		if ok, errs := a.v.ValidateHttpRequest(r); !ok {
			for _, e := range errs {
				a.Contract = append(a.Contract, fmt.Sprintf("request %s %s: %s: %s: %v", r.Method, r.URL.Path, e.Message, e.Reason, e.SchemaValidationErrors))
			}
		}
	}
	status, body, e := a.route(r, raw)
	if e != nil {
		in := M{"code": e.code, "message": "refused: " + e.code}
		for k, v := range e.extra {
			in[k] = v
		}
		status, body = e.status, M{"error": in}
	}
	if a.DropOnce && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/vms") && status == 202 {
		a.DropOnce = false
		panic(http.ErrAbortHandler)
	}
	out, _ := json.Marshal(body)
	if !a.OutsideVPN && !upload {
		res := &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(out)), Request: r}
		if ok, errs := a.v.ValidateHttpResponse(r, res); !ok {
			for _, e := range errs {
				a.Contract = append(a.Contract, fmt.Sprintf("response %d %s %s: %s: %s: %v", status, r.Method, r.URL.Path, e.Message, e.Reason, e.SchemaValidationErrors))
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(out)
}

func (a *API) id(prefix string) string {
	a.n++
	return fmt.Sprintf("%s-%012x", prefix, a.n)
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

func (a *API) start(kind string, vm, image string, apply func() *M) (int, any, *apiErr) {
	o := &op{polls: 2, apply: apply, doc: M{"id": a.id("op"), "kind": kind, "state": "queued", "step": "waiting", "created_at": now(), "vm": nil, "image": nil, "finished_at": nil, "error": nil}}
	if vm != "" {
		o.doc["vm"] = vm
		if v := a.VMs[vm]; v != nil {
			v.busy = true
		}
	}
	if image != "" {
		o.doc["image"] = image
	}
	if a.FailNext == kind {
		a.FailNext = ""
		o.apply = func() *M { return &M{"code": "platform_error", "message": "made to fail"} }
	}
	a.ops[o.doc["id"].(string)] = o
	return 202, o.doc, nil
}

func (a *API) advance(o *op) {
	if o.doc["state"] == "done" || o.doc["state"] == "failed" {
		return
	}
	o.polls--
	o.doc["state"], o.doc["step"] = "running", "working"
	if o.polls > 0 {
		return
	}
	if id, ok := o.doc["vm"].(string); ok && a.VMs[id] != nil {
		a.VMs[id].busy = false
	}
	o.doc["state"], o.doc["finished_at"] = "done", now()
	if e := o.apply(); e != nil {
		o.doc["state"], o.doc["error"] = "failed", *e
	}
}

func (a *API) usage() M {
	u := map[string]int{"vms": len(a.VMs), "images": len(a.Images)}
	for _, v := range a.VMs {
		u["vcpus"] += num(v.Doc["vcpus"])
		u["memory_mib"] += num(v.Doc["memory_mib"])
		u["disk_gib"] += num(v.Doc["disk_gib"])
	}
	out := M{}
	for k, l := range a.Limits {
		out[k] = M{"used": u[k], "limit": l}
	}
	return out
}

func (a *API) quota(name string, more int) *apiErr {
	used := a.usage()[name].(M)["used"].(int)
	if used+more > a.Limits[name] {
		return &apiErr{409, "quota_exceeded", M{"quota": name, "used": used, "limit": a.Limits[name], "requested": more}}
	}
	return nil
}

func num(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	}
	return 0
}

func or(v, def any) any {
	if v == nil {
		return def
	}
	return v
}

func (a *API) route(r *http.Request, raw []byte) (int, any, *apiErr) {
	if a.OutsideVPN {
		return 404, nil, fail(404, "not_found")
	}
	if r.Header.Get("Authorization") != "Bearer "+Token {
		return 0, nil, fail(401, "unauthorized")
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/spaces/"), "/")
	if parts[0] != Space {
		return 0, nil, fail(404, "not_found")
	}
	parts = parts[1:]
	body := M{}
	if len(raw) > 0 && r.Header.Get("Content-Type") == "application/json" {
		if err := json.Unmarshal(raw, &body); err != nil {
			return 0, nil, fail(422, "invalid_request")
		}
	}
	if len(parts) == 0 {
		return 200, M{"id": Space, "name": "Demo", "suspended": false, "name_prefix": "demo-",
			"networks":     []M{{"id": "workers", "name": "Workers", "subnet": "192.0.2.0/24", "default": true}, {"id": "other", "name": "Other", "subnet": nil, "default": false}},
			"storages":     []M{{"id": "Nvme", "default": true}},
			"backup_plans": []M{{"id": "every-2h", "label": "Every two hours"}}, "cpu_types": []string{"x86-64-v2-AES", "x86-64-v3"},
			"usage": a.usage(), "max_upload_bytes": 20 << 30}, nil
	}
	write := r.Method != http.MethodGet
	if write && a.BusyTimes > 0 {
		a.BusyTimes--
		return 0, nil, fail(409, "operation_in_progress")
	}
	switch parts[0] {
	case "operations":
		if o := a.ops[parts[1]]; o != nil {
			a.advance(o)
			return 200, o.doc, nil
		}
	case "images":
		return a.images(r.Method, parts[1:], body, raw)
	case "vms":
		if len(parts) == 1 {
			return a.createVM(r, body)
		}
		if v := a.VMs[parts[1]]; v != nil {
			if write && v.busy {
				return 0, nil, fail(409, "operation_in_progress")
			}
			return a.vm(r.Method, parts[1], v, parts[2:], body)
		}
	}
	return 0, nil, fail(404, "not_found")
}

func (a *API) images(method string, parts []string, body M, raw []byte) (int, any, *apiErr) {
	if len(parts) == 0 {
		for _, i := range a.Images {
			if i["name"] == body["name"] {
				return 0, nil, fail(409, "name_taken")
			}
		}
		if e := a.quota("images", 1); e != nil {
			return 0, nil, e
		}
		id := a.id("img")
		a.Images[id] = M{"id": id, "name": body["name"], "format": body["format"], "state": "awaiting_content", "size_bytes": body["size_bytes"],
			"virtual_size_bytes": nil, "sha256": body["sha256"], "created_at": now(), "error": nil}
		return 201, a.Images[id], nil
	}
	img := a.Images[parts[0]]
	if img == nil {
		return 0, nil, fail(404, "not_found")
	}
	switch {
	case method == http.MethodGet:
		return 200, img, nil
	case method == http.MethodPut:
		sum := sha256.Sum256(raw)
		if len(raw) != num(img["size_bytes"]) || hex.EncodeToString(sum[:]) != img["sha256"] {
			return 0, nil, fail(422, "invalid_image")
		}
		img["state"] = "storing"
		return a.start("image.store", "", parts[0], func() *M {
			img["state"], img["virtual_size_bytes"] = "ready", 4<<30
			return nil
		})
	}
	for _, v := range a.VMs {
		if v.Doc["cdrom"] == parts[0] {
			return 0, nil, fail(409, "image_in_use")
		}
	}
	return a.start("image.delete", "", parts[0], func() *M { delete(a.Images, parts[0]); return nil })
}

func nextID(have []M, bus string) string {
	for n := 0; ; n++ {
		id := fmt.Sprintf("%s%d", bus, n)
		free := true
		for _, h := range have {
			free = free && h["id"] != id
		}
		if free {
			return id
		}
	}
}

func (a *API) disk(in M, have []M, boot bool) (M, *apiErr) {
	size := num(in["size_gib"])
	if img, ok := in["image"].(string); ok {
		i := a.Images[img]
		if i == nil {
			return nil, fail(422, "unknown_image")
		}
		if i["state"] != "ready" {
			return nil, fail(409, "image_not_ready")
		}
		if size == 0 {
			size = 4
		}
		if size < 4 {
			return nil, fail(422, "disk_too_small")
		}
	}
	return M{"id": nextID(have, in["bus"].(string)), "size_gib": size, "storage": or(in["storage"], "Nvme"), "boot": boot}, nil
}

func (a *API) nic(in M, have []M) M {
	a.n++
	return M{"id": nextID(have, "net"), "network": or(in["network"], "workers"), "model": in["model"],
		"mac": strings.ToUpper(or(in["mac"], fmt.Sprintf("BC:24:11:FF:00:%02X", a.n%256)).(string)), "connected": in["connected"]}
}

func sum(disks []M) int {
	n := 0
	for _, d := range disks {
		n += num(d["size_gib"])
	}
	return n
}

func (a *API) createVM(r *http.Request, body M) (int, any, *apiErr) {
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		return 0, nil, fail(400, "idempotency_key_required")
	}
	if id := a.keys[key]; id != "" {
		return 202, a.ops[id].doc, nil
	}
	name := body["name"].(string)
	if !strings.HasPrefix(name, "demo-") {
		return 0, nil, fail(422, "name_prefix")
	}
	for _, v := range a.VMs {
		if v.Doc["name"] == name {
			return 0, nil, fail(409, "name_taken")
		}
	}
	var disks, nics []M
	for i, d := range body["disks"].([]any) {
		doc, e := a.disk(d.(M), disks, i == 0)
		if e != nil {
			return 0, nil, e
		}
		disks = append(disks, doc)
	}
	nics = []M{}
	for _, n := range body["nics"].([]any) {
		nics = append(nics, a.nic(n.(M), nics))
	}
	cpu := body["cpu"].(M)
	vcpus := num(cpu["cores"]) * num(cpu["sockets"])
	for q, n := range map[string]int{"vms": 1, "vcpus": vcpus, "memory_mib": num(body["memory_mib"]), "disk_gib": sum(disks)} {
		if e := a.quota(q, n); e != nil {
			return 0, nil, e
		}
	}
	id := a.id("vm")
	v := &VM{Create: body, Doc: M{"id": id, "vmid": 100 + a.n, "name": name, "state": "creating", "power": "stopped", "tags": body["tags"], "vcpus": vcpus,
		"memory_mib": body["memory_mib"], "disk_gib": sum(disks), "backup_plan": body["backup_plan"], "created_at": now(), "description": body["description"],
		"cpu": M{"cores": cpu["cores"], "sockets": cpu["sockets"], "type": or(cpu["type"], "x86-64-v2-AES")}, "balloon_mib": body["balloon_mib"],
		"disks": disks, "nics": nics, "cdrom": body["cdrom"], "cloud_init": body["cloud_init"] != nil, "guest_agent": body["guest_agent"], "on_boot": body["on_boot"],
		"protected": body["protected"], "uptime_seconds": 0, "addresses": []string{}, "restart_required": false}}
	if s, ok := body["cloud_init"].(M); ok {
		v.Seeds = append(v.Seeds, s)
	}
	failing := a.FailNext == "vm.create"
	a.VMs[id] = v
	status, doc, _ := a.start("vm.create", id, "", func() *M {
		v.Doc["state"] = "ready"
		if body["start"] == true {
			v.Doc["power"] = "running"
		}
		return nil
	})
	if failing {
		a.ops[doc.(M)["id"].(string)].apply = func() *M {
			delete(a.VMs, id)
			return &M{"code": "no_capacity", "message": "made to fail"}
		}
	}
	a.keys[key] = doc.(M)["id"].(string)
	return status, doc, nil
}

func (a *API) vm(method, id string, v *VM, parts []string, body M) (int, any, *apiErr) {
	doc := v.Doc
	running := doc["power"] == "running"
	disks, nics := doc["disks"].([]M), doc["nics"].([]M)
	index := func(l []M, id string) int {
		for i := range l {
			if l[i]["id"] == id {
				return i
			}
		}
		return -1
	}
	if len(parts) == 0 {
		switch method {
		case http.MethodGet:
			return 200, doc, nil
		case http.MethodDelete:
			if doc["protected"] == true {
				return 0, nil, fail(409, "vm_protected")
			}
			return a.start("vm.delete", id, "", func() *M { delete(a.VMs, id); return nil })
		}
		more := 0
		if m, ok := body["memory_mib"]; ok {
			more = num(m) - num(doc["memory_mib"])
			if e := a.quota("memory_mib", num(m)*btoi(running)+more*btoi(!running)); e != nil && more > 0 {
				return 0, nil, e
			}
		}
		return a.start("vm.update", id, "", func() *M {
			for k, x := range body {
				if k == "cpu" {
					for ck, cv := range x.(M) {
						doc["cpu"].(M)[ck] = cv
					}
					doc["vcpus"] = num(doc["cpu"].(M)["cores"]) * num(doc["cpu"].(M)["sockets"])
				} else {
					doc[k] = x
				}
				if running && (k == "cpu" || k == "memory_mib") {
					doc["restart_required"] = true
				}
			}
			return nil
		})
	}
	switch parts[0] {
	case "power":
		action := body["action"]
		if (action == "start") == running {
			return 0, nil, fail(409, "wrong_power_state")
		}
		return a.start("vm.power", id, "", func() *M {
			if action == "start" {
				doc["power"] = "running"
			} else if !a.IgnoreShutdown {
				doc["power"], doc["restart_required"] = "stopped", false
			}
			return nil
		})
	case "disks":
		if method == http.MethodPost {
			d, e := a.disk(body, disks, false)
			if e != nil {
				return 0, nil, e
			}
			if e := a.quota("disk_gib", num(d["size_gib"])); e != nil {
				return 0, nil, e
			}
			return a.start("disk.add", id, "", func() *M { doc["disks"] = append(disks, d); doc["disk_gib"] = sum(doc["disks"].([]M)); return nil })
		}
		i := index(disks, parts[1])
		if i < 0 {
			return 0, nil, fail(404, "not_found")
		}
		if method == http.MethodPatch {
			if num(body["size_gib"]) <= num(disks[i]["size_gib"]) {
				return 0, nil, fail(422, "disk_only_grows")
			}
			return a.start("disk.resize", id, "", func() *M { disks[i]["size_gib"] = body["size_gib"]; doc["disk_gib"] = sum(disks); return nil })
		}
		if running {
			return 0, nil, fail(409, "vm_running")
		}
		if disks[i]["boot"] == true {
			return 0, nil, fail(409, "boot_disk")
		}
		return a.start("disk.delete", id, "", func() *M {
			doc["disks"] = append(append([]M{}, disks[:i]...), disks[i+1:]...)
			doc["disk_gib"] = sum(doc["disks"].([]M))
			return nil
		})
	case "nics":
		if method == http.MethodPost {
			return a.start("nic.add", id, "", func() *M { doc["nics"] = append(nics, a.nic(body, nics)); return nil })
		}
		i := index(nics, parts[1])
		if i < 0 {
			return 0, nil, fail(404, "not_found")
		}
		if method == http.MethodPatch {
			return a.start("nic.update", id, "", func() *M {
				for k, x := range body {
					if k != "rate_mbps" {
						nics[i][k] = x
					}
				}
				return nil
			})
		}
		return a.start("nic.delete", id, "", func() *M { doc["nics"] = append(append([]M{}, nics[:i]...), nics[i+1:]...); return nil })
	case "cdrom":
		return a.start("cdrom.set", id, "", func() *M { doc["cdrom"] = body["image"]; return nil })
	case "cloud-init":
		if running {
			return 0, nil, fail(409, "vm_running")
		}
		if method == http.MethodDelete {
			return a.start("cloud_init.delete", id, "", func() *M { doc["cloud_init"] = false; return nil })
		}
		return a.start("cloud_init.set", id, "", func() *M { doc["cloud_init"] = true; v.Seeds = append(v.Seeds, body); return nil })
	}
	return 0, nil, fail(404, "not_found")
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
