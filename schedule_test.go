package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// the expected times come from the web app's own code (shared/schedule.js computeNextRun, run with TZ=UTC), so the Go port is checked against it
func TestScheduleMatchesTheWebApp(t *testing.T) {
	raw, err := os.ReadFile("testdata/schedule-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Cron struct {
			Schedule
			LastRunAt int64 `json:"lastRunAt"`
		} `json:"cron"`
		Now  int64  `json:"now"`
		Next *int64 `json:"next"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		now := time.UnixMilli(c.Now).In(time.UTC)
		base := now
		if c.Cron.LastRunAt != 0 {
			base = time.UnixMilli(c.Cron.LastRunAt).In(time.UTC)
		}
		got := c.Cron.Schedule.next(base)
		if c.Next == nil {
			if c.Cron.Mode == "manual" && !c.Cron.Schedule.nextRun(time.Time{}, time.Time{}, now).IsZero() {
				t.Fatalf("manual must have no next run")
			}
			continue
		}
		if got.UnixMilli() != *c.Next {
			t.Fatalf("%+v from %s: got %s, the web app says %s", c.Cron.Schedule, now, got, time.UnixMilli(*c.Next).UTC())
		}
	}
}

func TestDueForEachMode(t *testing.T) {
	utc := time.UTC
	at := func(s string) time.Time { x, _ := time.ParseInLocation("2006-01-02T15:04", s, utc); return x }
	weekdays := Schedule{Mode: "weekly", Days: []int{1, 2, 3, 4, 5}, Time: "09:00"}
	created := at("2026-12-21T08:00") // a Monday
	if weekdays.due(time.Time{}, created, at("2026-12-21T08:59")) || !weekdays.due(time.Time{}, created, at("2026-12-21T09:00")) {
		t.Fatal("due at its time")
	}
	last := at("2026-12-21T09:00")
	if weekdays.due(last, created, at("2026-12-21T20:00")) || !weekdays.due(last, created, at("2026-12-22T09:00")) {
		t.Fatal("once a day")
	}
	if !weekdays.due(last, created, at("2026-12-26T12:00")) { // the daemon was off over the weekend: it catches up once
		t.Fatal("a missed run happens when the daemon is back")
	}
	sat := at("2026-12-26T09:00")
	if weekdays.due(at("2026-12-25T09:00"), created, sat) { // a Saturday: not a day
		t.Fatal("not on a day that is off")
	}
	once := Schedule{Mode: "once", Datetime: "2026-12-30T09:00"}
	if once.due(time.Time{}, created, at("2026-12-30T08:59")) || !once.due(time.Time{}, created, at("2026-12-30T09:00")) || once.due(at("2026-12-30T09:00"), created, at("2026-12-31T09:00")) {
		t.Fatal("once: at its time, and only once")
	}
	if (Schedule{Mode: "manual"}).due(time.Time{}, created, at("2027-01-01T00:00")) {
		t.Fatal("manual never runs by itself")
	}
	iv := Schedule{Mode: "interval", IntervalSec: 600}
	if iv.due(time.Time{}, created, at("2026-12-21T08:09")) || !iv.due(time.Time{}, created, at("2026-12-21T08:10")) {
		t.Fatal("interval from when it was made")
	}
}

func TestTasksAPI(t *testing.T) {
	t.Setenv("ZOD_DAEMON_DIR", t.TempDir())
	d := newDaemon("admin-token-admin-token-admin-token", func(string, ...any) {})
	srv := httptest.NewServer(d.handler())
	defer srv.Close()
	call := func(method, path, body string) (int, map[string]any) {
		return do(t, method, srv.URL+path, d.admin, "", body)
	}
	body := `{"name":"morning","title":"Morning","what":"say hello","script":"console.log('hi')","schedule":{"mode":"weekly","days":[1,2,3,4,5],"time":"09:00"}}`
	if c, o := call("POST", "/api/daemon/tasks/save", body); c != 200 || o["ok"] != true {
		t.Fatalf("save: %d %v", c, o)
	}
	if c, _ := call("POST", "/api/daemon/tasks/save", body); c != 400 {
		t.Fatalf("a second save of the same name needs replace: %d", c)
	}
	_ = updateTask("morning", func(x *Task) { x.LastRun, x.LastStatus = "2026-12-21T09:00:00Z", "ok" })
	again := strings.Replace(strings.Replace(body, `"morning"`, `"morning"`, 1), `"say hello"`, `"say hello again"`, 1)
	again = strings.TrimSuffix(again, "}") + `,"replace":true}`
	if c, o := call("POST", "/api/daemon/tasks/save", again); c != 200 {
		t.Fatalf("replace: %d %v", c, o)
	}
	tk, _ := findTask("morning")
	if tk.What != "say hello again" || tk.LastStatus != "ok" {
		t.Fatalf("a replace keeps the history and takes the new words: %+v", tk)
	}
	if c, _ := call("POST", "/api/daemon/tasks/save", `{"name":"Bad Name","script":"x","every":"1h"}`); c != 400 {
		t.Fatal("a bad name")
	}
	if c, _ := call("POST", "/api/daemon/tasks/save", `{"name":"two","script":"x","every":"1h","daily":"09:00"}`); c != 400 {
		t.Fatal("two schedules")
	}
	if c, _ := call("POST", "/api/daemon/tasks/save", `{"name":"empty","script":"  ","every":"1h"}`); c != 400 {
		t.Fatal("an empty script")
	}
	call("POST", "/api/daemon/tasks/set", `{"name":"morning","enabled":false}`)
	if tk, _ := findTask("morning"); tk.Enabled {
		t.Fatal("not switched off")
	}
	_, list := call("GET", "/api/daemon/tasks", "")
	row := list["tasks"].([]any)[0].(map[string]any)
	if row["title"] != "Morning" || row["scheduleSpec"] == nil || row["enabled"] != false {
		t.Fatalf("list: %v", row)
	}
	if c, _ := call("GET", "/api/daemon/tasks/log?name=morning", ""); c != 200 {
		t.Fatal("log")
	}
	if c, _ := call("POST", "/api/daemon/tasks/remove", `{"name":"morning"}`); c != 200 {
		t.Fatal("remove")
	}
	if _, err := os.Stat(tasksDir() + "/morning"); err == nil {
		t.Fatal("the folder must go")
	}
	if c, _ := call("POST", "/api/daemon/tasks/remove", `{"name":"morning"}`); c != 404 {
		t.Fatal("removing twice")
	}
}

func TestAppOriginAndLink(t *testing.T) {
	t.Setenv("ZOD_DAEMON_DIR", t.TempDir())
	if !originAllowed("https://zodagent.github.io", Config{}) || originAllowed("https://evil.example", Config{}) || originAllowed("https://zodagent.github.io.evil.example", Config{}) {
		t.Fatal("only the web app's own origin is allowed by default")
	}
	l := appLink(8785, "AB12CD34")
	if l != "https://zodagent.github.io/zod-pwa/#code=AB12CD34&daemon=8785" {
		t.Fatalf("link: %s", l)
	}
	// the web app, from its allowed origin, can read the hello and pair with a code, through CORS
	d := newDaemon("admin-token-admin-token-admin-token", func(string, ...any) {})
	srv := httptest.NewServer(d.handler())
	defer srv.Close()
	req, _ := http.NewRequest("OPTIONS", srv.URL+"/mcp", nil)
	req.Header.Set("Origin", "https://zodagent.github.io")
	req.Header.Set("Access-Control-Request-Method", "POST")
	req.Header.Set("Access-Control-Request-Headers", "authorization, content-type")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 204 || resp.Header.Get("Access-Control-Allow-Origin") != "https://zodagent.github.io" || resp.Header.Get("Access-Control-Allow-Private-Network") != "true" {
		t.Fatalf("preflight: %v %v %v", err, resp.StatusCode, resp.Header)
	}
}
