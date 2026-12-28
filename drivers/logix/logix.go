package logix

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/danomagnum/admin"
	"github.com/danomagnum/gologix"
)

type LogixDriver struct {
	DriverName   string
	m            sync.RWMutex
	client       *gologix.Client
	on_scan      map[string]*readdata
	close_signal context.CancelFunc
	status       string
	Rate         time.Duration
	IP           string
	Path         string
}

func NewLogixDriver(name, ip, path string, rate time.Duration) *LogixDriver {

	drv := &LogixDriver{
		IP:         ip,
		DriverName: name,
		on_scan:    make(map[string]*readdata),
		client:     gologix.NewClient(ip),
		status:     "Never Started",
		Rate:       rate,
		Path:       path,
	}
	p, err := gologix.ParsePath(path)
	if err != nil {
		log.Panicf("bad path: %v", err)
	}
	drv.client.Controller.Path = p
	return drv
}

type readdata struct {
	lastreq  time.Time // last time a client asked for this tag
	lastread time.Time // last time the value was successfully read from the controller
	value    any
}

// tags nobody has asked for in this long are dropped from the scan list.
const scanExpiry = time.Minute

// staleAfter is how old a scanned value can get before Read reports an error instead of
// returning it.  It allows for a few missed scans so a single slow read doesn't flag everything.
func (drv *LogixDriver) staleAfter() time.Duration {
	return max(3*drv.Rate, 5*time.Second)
}

func (drv *LogixDriver) Read(key string) (any, error) {
	drv.m.Lock()
	if dat, ok := drv.on_scan[key]; ok {
		defer drv.m.Unlock()
		dat.lastreq = time.Now()
		if age := time.Since(dat.lastread); age > drv.staleAfter() {
			return nil, fmt.Errorf("value for %s is stale: last read %v ago", key, age.Round(time.Second))
		}
		return dat.value, nil
	}
	drv.m.Unlock()

	// new tag we need to read the value and add then to the scan list.
	val, err := drv.client.Read_single(key, gologix.CIPTypeUnknown, 1)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	drv.m.Lock()
	drv.on_scan[key] = &readdata{value: val, lastreq: now, lastread: now}
	drv.m.Unlock()
	return val, nil
}

func (drv *LogixDriver) Write(key string, value string) error {
	// the way this worked in the python version, we would pass the form value into pylogix's write and
	// because python is duck typed it would just work.  Here though we can't do that.  So we'll read the
	// tag first, and then convert the value into the same type that was returned when we did the read
	// and then we can finally do the write
	r, err := drv.client.Read_single(key, gologix.CIPTypeUnknown, 1)
	if err != nil {
		err = fmt.Errorf("problem reading %s before a write: %v", key, err)
		log.Print(err.Error())
		return err
	}
	typed, err := convertTypeFromString(value, r)
	if err != nil {
		err = fmt.Errorf("problem converting %s to a %T before a write: %v", key, r, err)
		log.Print(err.Error())
		return err
	}
	return drv.client.Write(key, typed)
}

func (drv *LogixDriver) Start() error {
	drv.status = "starting"
	ctx, cancel := context.WithCancel(context.Background())
	drv.close_signal = cancel
	go drv.run(ctx)
	return nil
}

func (drv *LogixDriver) Stop() error {
	drv.status = "stopping"
	drv.close_signal()
	return nil
}

func (drv *LogixDriver) Status() string {
	return drv.status
}

func (drv *LogixDriver) Name() string {
	return drv.DriverName
}

func (drv *LogixDriver) run(ctx context.Context) {
	drv.client.Connect()
	if drv.client.Connected() {
		drv.status = "running. connected."
	} else {
		drv.status = "running. no connection."
	}
	defer func() {
		drv.client.Disconnect()
		drv.status = "stopped"
	}()

	t := time.NewTicker(drv.Rate)

	for {
		select {
		case <-t.C:
			drv.scan()
		case <-ctx.Done():
			return

		}
	}
}

// scan updates all on-scan tags and purges ones that are no longer being requested.
func (drv *LogixDriver) scan() {
	tags := drv.activeTags()
	types := make([]gologix.CIPType, len(tags))
	elements := make([]int, len(tags))
	for i := range tags {
		types[i] = gologix.CIPTypeUnknown
		elements[i] = 1
	}

	// The lock is not held here so a slow or dead controller can't block Read.
	vals, err := drv.client.ReadList(tags, types, elements)

	drv.m.Lock()
	defer drv.m.Unlock()
	if err != nil {
		log.Printf("error reading tags in driver %s: %v", drv.DriverName, err)
		drv.status = fmt.Sprintf("error: %v", err)
		return
	}
	now := time.Now()
	for i := range tags {
		if dat, ok := drv.on_scan[tags[i]]; ok {
			dat.value = vals[i]
			dat.lastread = now
		}
	}
}

// activeTags drops expired tags from the scan list and returns the names of the rest.
func (drv *LogixDriver) activeTags() []string {
	drv.m.Lock()
	defer drv.m.Unlock()
	tags := make([]string, 0, len(drv.on_scan))
	for k, dat := range drv.on_scan {
		if time.Since(dat.lastreq) > scanExpiry {
			delete(drv.on_scan, k)
			continue
		}
		tags = append(tags, k)
	}
	return tags
}

func (drv *LogixDriver) Change(a *admin.Admin, new_data any) {
	n, ok := new_data.(*LogixDriver)
	if !ok {
		log.Printf("shoudl have gotten a *LogixDriver???")
		return
	}
	p, err := gologix.ParsePath(n.Path)
	if err != nil {
		log.Printf("settings for %s not changed, bad path %q: %v", drv.DriverName, n.Path, err)
		return
	}
	drv.client.Disconnect()
	drv.client.Controller.IpAddress = n.IP
	drv.client.Controller.Path = p
	drv.client.Connect()
	drv.IP = n.IP
	drv.Path = n.Path
	drv.Rate = n.Rate
	if drv.DriverName != n.DriverName {
		a.UnRegisterStruct(drv.DriverName)
		drv.DriverName = n.DriverName
		a.RegisterStruct(drv.DriverName, drv)
	}
}
