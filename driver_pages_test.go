package main

import (
	"net/url"
	"testing"
	"time"

	"github.com/danomagnum/admin"
)

// test_driver takes changes the same way as the logix driver.
type test_driver struct {
	DriverName string
	Rate       time.Duration
	Path       string
	On         bool
	hidden     int
}

func (d *test_driver) Change(a *admin.Admin, val any) {
	n := val.(*test_driver)
	if n.Path == "bad" {
		return
	}
	a.UnRegisterStruct(d.DriverName)
	d.DriverName, d.Rate, d.Path, d.On = n.DriverName, n.Rate, n.Path, n.On
	a.RegisterStruct(d.DriverName, d)
}

func TestDriverPages(t *testing.T) {
	base := auth_server(t)
	Admin = admin.NewAdmin(admin.SetDurationTimebase(time.Millisecond))
	d := &test_driver{DriverName: "PLC", Rate: time.Second, Path: `1,0"><b>`, On: true}
	Admin.RegisterStruct("PLC", d)
	Admin.RegisterStruct("Other", &test_driver{DriverName: "Other"})
	Admin.RegisterFunc("New Driver", func() { Admin.RegisterStruct("New Driver", &test_driver{DriverName: "New Driver"}) })

	b := new_browser(t, base)
	b.expect(303, "/admin/", "POST", "/setup", setup("dan", "long enough", "long enough"))
	b.expect(200, "", "GET", "/admin/edit/PLC", nil)
	b.expect(404, "", "GET", "/admin/edit/Nope", nil)
	b.expect(404, "", "GET", "/admin/static/ace.js", nil) // the package's own pages are gone

	form := func(name, rate, path string, on ...string) url.Values {
		return url.Values{"DriverName": {name}, "Rate": {rate}, "Path": {path}, "On": on}
	}
	before := *d
	for _, bad := range []url.Values{form("", "5", "1"), form("PLC", "", "1"), form("PLC", "x", "1"), form("PLC", "0", "1"),
		form("PLC", "NaN", "1"), form("Other", "5", "1"), form("PLC", "5", ""), form("PLC", "5", "bad")} {
		b.expect(400, "", "POST", "/admin/edit/PLC", bad)
		if *d != before {
			t.Errorf("%v was accepted: %+v", bad, *d)
		}
	}
	b.expect(303, "/admin/edit/New%20PLC?saved", "POST", "/admin/edit/PLC", form(" New PLC ", "250", "1,1", "false"))
	if (*d != test_driver{DriverName: "New PLC", Rate: 250 * time.Millisecond, Path: "1,1"}) {
		t.Errorf("got %+v", *d)
	}
	b.expect(200, "", "GET", "/admin/edit/New%20PLC?saved", nil)
	b.expect(303, "/admin/edit/New%20PLC?saved", "POST", "/admin/edit/New%20PLC", form("New PLC", "250", "1,1", "false", "true"))
	if !d.On {
		t.Error("the checkbox didn't work")
	}
	b.expect(303, "/admin/edit/New%20Driver", "POST", "/admin/call/New%20Driver", url.Values{})
	b.expect(200, "", "GET", "/admin/edit/New%20Driver", nil)
}
