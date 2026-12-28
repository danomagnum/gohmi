package main

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type test_config struct {
	DriverName string         `json:"drivername"`
	Rate       time.Duration  `json:"rate"`
	On         bool           `json:"on"`
	Other      map[string]any `json:"other,omitempty"` // can't be shown, but has to be kept
}

type test_driver struct {
	config  test_config
	running bool
}

func (d *test_driver) Read(string) (any, error)   { return d.config.Rate.Milliseconds(), nil }
func (d *test_driver) Write(string, string) error { return nil }
func (d *test_driver) Start() error               { d.running = true; return nil }
func (d *test_driver) Stop() error                { d.running = false; return nil }
func (d *test_driver) Status() string             { return "ok" }
func (d *test_driver) Name() string               { return d.config.DriverName }
func (d *test_driver) Config() any                { config := d.config; return &config }

func TestDriverPages(t *testing.T) {
	base := auth_server(t)
	t.Cleanup(func() { drivers, driver_problems = map[string]loaded_driver{}, nil })
	driver_kinds = []*driver_kind{{"test", "Test", func() any { return &test_config{Rate: time.Second} }, func(config any) (Driver, error) {
		c := *config.(*test_config)
		if c.Rate == 13*time.Millisecond {
			return nil, errors.New("unlucky")
		}
		return &test_driver{config: c}, nil
	}}}
	dir := filepath.Join(*configDir, "test")
	os.Mkdir(dir, 0755)
	write := func(file, src string) {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(file string) string {
		data, _ := os.ReadFile(filepath.Join(dir, file))
		return string(data)
	}
	expect_drivers := func(want string) {
		t.Helper()
		if got := strings.Join(driver_names(), ","); got != want {
			t.Errorf("got drivers %s, expected %s", got, want)
		}
	}
	write("a.json", `{"drivername": "PLC", "rate": 5000000, "other": {"a": 1}}`)
	write("b.json", `{"drivername": "PLC"}`)
	write("c.json", `{`)
	write("d.json", `{"drivername": "a/b"}`)
	write("e.json", `{"drivername": "Other"}`)
	load_drivers()
	expect_drivers("Other,PLC")
	if len(driver_problems) != 3 {
		t.Errorf("problems: %v", driver_problems)
	}

	b := new_browser(t, base)
	b.expect(303, "/admin/", "POST", "/setup", setup("dan", "long enough", "long enough"))
	b.expect(200, "", "GET", "/admin/", nil)
	b.expect(200, "", "GET", "/admin/edit/PLC", nil)
	b.expect(404, "", "GET", "/admin/edit/Nope", nil)
	b.expect(200, "", "GET", "/admin/new/test", nil)
	b.expect(404, "", "GET", "/admin/new/nope", nil)

	form := func(name, rate string, on ...string) url.Values {
		return url.Values{"DriverName": {name}, "Rate": {rate}, "On": on}
	}
	first, _ := get_driver("PLC")
	before := read("a.json")
	for _, bad := range []url.Values{form("", "5"), form("PLC", ""), form("PLC", "x"), form("PLC", "0"), form("PLC", "-1"),
		form("PLC", "1.5"), form("Other", "5"), form("a/b", "5"), form("PLC", "13")} {
		b.expect(400, "", "POST", "/admin/edit/PLC", bad)
		b.expect(400, "", "POST", "/admin/new/test", bad)
	}
	if now, _ := get_driver("PLC"); now != first || !first.Driver.(*test_driver).running || read("a.json") != before {
		t.Error("a refused change did something")
	}
	expect_drivers("Other,PLC")

	b.expect(303, "/admin/edit/New%20PLC?saved", "POST", "/admin/edit/PLC", form(" New PLC ", "250", "true"))
	expect_drivers("New PLC,Other")
	changed, _ := get_driver("New PLC")
	if first.Driver.(*test_driver).running || !changed.Driver.(*test_driver).running {
		t.Error("the old driver should be stopped and the new one running")
	}
	b.expect(404, "", "GET", "/read/PLC/x", nil)
	b.expect(200, "", "GET", "/read/New%20PLC/x", nil)

	b.expect(303, "/admin/edit/a?saved", "POST", "/admin/new/test", form("a", "20"))
	b.expect(200, "", "GET", "/read/a/x", nil)
	if read("c.json") != "{" || read("a_2.json") == "" {
		t.Error("a new driver should get a file of its own")
	}

	// It all has to still be there after a restart.
	os.Remove(filepath.Join(dir, "b.json")) // the name it wanted is free now
	load_drivers()
	expect_drivers("New PLC,Other,a")
	if d, _ := get_driver("New PLC"); d.Driver != nil {
		c := d.Config().(*test_config)
		if c.Rate != 250*time.Millisecond || !c.On || c.Other["a"] != 1.0 {
			t.Errorf("got %+v", c)
		}
	}
}
