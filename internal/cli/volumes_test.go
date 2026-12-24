package cli

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sakuralaaa/Atoll/internal/api"
)

func TestParseVolume(t *testing.T) {
	for in, want := range map[string]api.Volume{
		"data:/data":         {Name: "data", MountPath: "/data"},
		"/var/lib/My_App/":   {Name: "my-app", MountPath: "/var/lib/My_App"},
		"cfg:/etc/app:ro":    {Name: "cfg", MountPath: "/etc/app", ReadOnly: true},
		"/config:ro":         {Name: "config", MountPath: "/config", ReadOnly: true},
		"/srv/x:rw":          {Name: "x", MountPath: "/srv/x"},
		" pg:/var/lib/pg/. ": {Name: "pg", MountPath: "/var/lib/pg"},
	} {
		got, err := ParseVolume(in)
		if err != nil || got != want {
			t.Errorf("%q: %+v %v, want %+v", in, got, err, want)
		}
	}
	for _, bad := range []string{"data", "data:/", "/", "Data:/data", "x:relative", "a_b:/x", ":/data"} {
		if _, err := ParseVolume(bad); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
}

func TestMergeVolumes(t *testing.T) {
	cur := []api.Volume{{Name: "data", MountPath: "/data"}, {Name: "old", MountPath: "/srv/old", HostPath: "/opt/old"}}
	out, changed, err := mergeVolumes(cur, []api.Volume{{Name: "data", MountPath: "/data"}})
	if err != nil || changed || len(out) != 2 {
		t.Fatalf("same volume: %v %v %v", out, changed, err)
	}
	out, changed, err = mergeVolumes(cur, []api.Volume{{Name: "old", MountPath: "/srv/old", ReadOnly: true}, {Name: "logs", MountPath: "/logs"}})
	if err != nil || !changed || len(out) != 3 || out[1].HostPath != "/opt/old" || !out[1].ReadOnly || out[2].Name != "logs" {
		t.Fatalf("merge: %+v %v %v", out, changed, err)
	}
	if cur[1].ReadOnly {
		t.Fatal("cur must not be modified")
	}
	if _, _, err := mergeVolumes(cur, []api.Volume{{Name: "other", MountPath: "/data"}}); err == nil {
		t.Fatal("same mount path under another name must fail")
	}
}

// volumeFake answers PATCH /services/svc_1 by applying the volumes in the body.
func volumeFake(t *testing.T) (*fakePanel, string) {
	f, srv := newFake(t)
	f.services = []api.Service{{ID: "svc_1", Name: "api", ProjectID: "prj_1", Image: "ghcr.io/me/app:v1",
		Volumes: []api.Volume{{Name: "data", MountPath: "/data"}}}}
	f.extra = func(w http.ResponseWriter, r *http.Request, key string, body []byte) bool {
		if key != "PATCH /services/svc_1" {
			return false
		}
		var p struct {
			Volumes []api.Volume `json:"volumes"`
			Image   string       `json:"image"`
		}
		json.Unmarshal(body, &p)
		s := f.services[0]
		if p.Volumes != nil {
			s.Volumes = p.Volumes
		}
		if p.Image != "" {
			s.Image = p.Image
		}
		writeJSON(w, 200, s)
		return true
	}
	return f, srv.URL
}

func patchedVolumes(t *testing.T, f *fakePanel) []api.Volume {
	t.Helper()
	var p map[string]json.RawMessage
	json.Unmarshal(f.bodies["PATCH /services/svc_1"], &p)
	raw, ok := p["volumes"]
	if !ok {
		t.Fatalf("no volumes in patch %s", f.bodies["PATCH /services/svc_1"])
	}
	var v []api.Volume
	json.Unmarshal(raw, &v)
	return v
}

func TestVolumesCLI(t *testing.T) {
	f, url := volumeFake(t)
	r := runCLI(t, url, "", "volumes", "ls", "-s", "api")
	if r.e != nil || !strings.Contains(r.out, "data") || !strings.Contains(r.out, "/data") {
		t.Fatalf("ls: %+v", r)
	}
	r = runCLI(t, url, "", "volumes", "add", "/etc/app", "logs:/var/log/app", "-s", "api", "--ro", "--owner", "1000:1000")
	if r.e != nil || !strings.Contains(r.out, "redeploying") {
		t.Fatalf("add: %+v", r)
	}
	v := patchedVolumes(t, f)
	if len(v) != 3 || v[0].Name != "data" || v[1] != (api.Volume{Name: "app", MountPath: "/etc/app", ReadOnly: true, Owner: "1000:1000"}) || v[2].Name != "logs" {
		t.Fatalf("patched %+v", v)
	}
	if r := runCLI(t, url, "", "volumes", "add", "data", "-s", "api"); r.e == nil {
		t.Fatal("bad spec must fail")
	}
	if r := runCLI(t, url, "", "volumes", "add", "/data", "-s", "api", "--owner", "bob"); r.e == nil {
		t.Fatal("bad owner must fail")
	}
	f.bodies = map[string][]byte{}
	r = runCLI(t, url, "", "volumes", "add", "data:/data", "-s", "api")
	if _, patched := f.bodies["PATCH /services/svc_1"]; r.e != nil || !strings.Contains(r.out, "unchanged") || patched {
		t.Fatalf("unchanged: %+v", r)
	}
	r = runCLI(t, url, "", "volumes", "rm", "data", "-s", "api")
	if r.e != nil || len(patchedVolumes(t, f)) != 0 || !strings.Contains(r.out, "data kept") {
		t.Fatalf("rm: %+v %s", r, f.bodies["PATCH /services/svc_1"])
	}
	if r := runCLI(t, url, "", "volumes", "rm", "nope", "-s", "api"); r.e == nil || !strings.Contains(r.e.Error(), "no volume") {
		t.Fatalf("rm unknown: %+v", r)
	}
	if r := runCLI(t, url, "", "volumes", "ls"); r.e == nil {
		t.Fatal("-s required")
	}
}

func TestDeployVolumes(t *testing.T) {
	f, url := volumeFake(t)
	// new service: volumes in the create request
	r := runCLI(t, url, "", "deploy", "ghcr.io/me/web:v1", "-p", "web", "--volume", "data:/data", "--volume", "/config:ro")
	if r.e != nil {
		t.Fatalf("create: %+v", r)
	}
	var s api.Service
	json.Unmarshal(f.bodies["POST /projects/prj_1/services"], &s)
	if len(s.Volumes) != 2 || s.Volumes[1] != (api.Volume{Name: "config", MountPath: "/config", ReadOnly: true}) {
		t.Fatalf("create body %s", f.bodies["POST /projects/prj_1/services"])
	}
	// existing service: added, others kept
	r = runCLI(t, url, "", "deploy", "ghcr.io/me/app:v1", "-p", "web", "--name", "api", "--volume", "/cache")
	if r.e != nil {
		t.Fatalf("update: %+v", r)
	}
	if v := patchedVolumes(t, f); len(v) != 2 || v[0].Name != "data" || v[1].Name != "cache" {
		t.Fatalf("patched %+v", v)
	}
	if r := runCLI(t, url, "", "deploy", "--template", "postgres", "-p", "web", "--volume", "/x"); r.e == nil {
		t.Fatal("--volume with --template must fail")
	}
	if r := runCLI(t, url, "", "deploy", "ghcr.io/me/web:v1", "-p", "web", "--volume", "nope"); r.e == nil {
		t.Fatal("bad --volume must fail")
	}
}

func TestMCPVolumes(t *testing.T) {
	f, url := volumeFake(t)
	app := &App{Version: "test", URL: url, Token: "atl_pat_test", ConfigPath: filepath.Join(t.TempDir(), "c.json")}
	if isErr, txt := mcpCall(t, app, "volume_list", map[string]any{"service": "api"}); isErr || !strings.Contains(txt, `"mount_path": "/data"`) {
		t.Fatalf("list: %v %s", isErr, txt)
	}
	isErr, txt := mcpCall(t, app, "volume_add", map[string]any{"service": "api", "mount_path": "/uploads", "name": "files", "owner": "1001"})
	if isErr || !strings.Contains(txt, "redeploying") {
		t.Fatalf("add: %v %s", isErr, txt)
	}
	if v := patchedVolumes(t, f); len(v) != 2 || v[1] != (api.Volume{Name: "files", MountPath: "/uploads", Owner: "1001"}) {
		t.Fatalf("patched %+v", v)
	}
	if isErr, _ := mcpCall(t, app, "volume_add", map[string]any{"service": "api", "mount_path": "rel"}); !isErr {
		t.Fatal("relative path must fail")
	}
	if isErr, txt := mcpCall(t, app, "volume_remove", map[string]any{"service": "api", "names": []any{"data"}}); isErr || len(patchedVolumes(t, f)) != 0 {
		t.Fatalf("remove: %v %s", isErr, txt)
	}
	isErr, txt = mcpCall(t, app, "service_deploy", map[string]any{"project": "web", "image": "ghcr.io/me/app:v2", "name": "api", "volumes": []any{"cache:/cache"}})
	if isErr {
		t.Fatalf("deploy: %s", txt)
	}
	if v := patchedVolumes(t, f); len(v) != 2 || v[1].Name != "cache" {
		t.Fatalf("deploy patched %+v", v)
	}
}
