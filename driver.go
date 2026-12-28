package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"gohmi/drivers/hmitags"
	"gohmi/drivers/logix"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type Driver interface {
	Read(key string) (any, error)
	Write(key string, value string) error
	Start() error
	Stop() error
	Status() string
	Name() string
	Config() any // a pointer to a copy of the settings, like the one it was made from
}

// driver_kind is a type of driver.  Each driver has its settings in a json file in the kind's directory,
// inside the config directory.
type driver_kind struct {
	Dir   string
	Title string
	Blank func() any // a pointer to the settings for a new driver.  The admin page shows its exported fields
	New   func(config any) (Driver, error)
}

var driver_kinds = []*driver_kind{
	{"logix", "Logix",
		func() any { return &logix.LogixConfig{Rate: time.Second, Path: "1,0"} },
		func(config any) (Driver, error) { return logix.NewLogixDriver(*config.(*logix.LogixConfig)) }},
	{"hmitags", "HMI tag",
		func() any { return &hmitags.TagConfig{} },
		func(config any) (Driver, error) { return hmitags.NewTagStore(*config.(*hmitags.TagConfig)), nil }},
}

type loaded_driver struct {
	Driver
	kind *driver_kind
	file string
}

var drivers = map[string]loaded_driver{}
var driver_problems []string // config files that couldn't be used
var drivers_mutex sync.RWMutex

// driver_change_mutex is held while a driver is being added or changed.
var driver_change_mutex sync.Mutex

func get_driver(name string) (loaded_driver, bool) {
	drivers_mutex.RLock()
	defer drivers_mutex.RUnlock()
	d, ok := drivers[name]
	return d, ok
}

// load_drivers makes and starts every driver in the config directory.
func load_drivers() {
	drivers_mutex.Lock()
	defer drivers_mutex.Unlock()
	drivers, driver_problems = map[string]loaded_driver{}, nil
	for _, kind := range driver_kinds {
		files, err := filepath.Glob(filepath.Join(*configDir, kind.Dir, "*.json"))
		if err != nil {
			log.Printf("problem looking for %s drivers: %v", kind.Title, err)
		}
		for _, file := range files {
			log.Printf("loading %s", file)
			if err := load_driver(kind, file); err != nil {
				problem := fmt.Sprintf("%s: %v", file, err)
				log.Printf("problem loading driver %s", problem)
				driver_problems = append(driver_problems, problem)
			}
		}
	}
}

func load_driver(kind *driver_kind, file string) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	config := kind.Blank()
	if err := json.Unmarshal(data, config); err != nil {
		return err
	}
	d, err := kind.New(config)
	if err != nil {
		return err
	}
	if d.Name() == "" || strings.Contains(d.Name(), "/") {
		return fmt.Errorf("bad driver name %q", d.Name())
	}
	if other, ok := drivers[d.Name()]; ok {
		return fmt.Errorf("%s already has a driver called %s", other.file, d.Name())
	}
	if err := d.Start(); err != nil {
		return err
	}
	drivers[d.Name()] = loaded_driver{d, kind, file}
	return nil
}

var driver_name_re = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _-]{0,49}$`)

// save_driver writes the settings to the driver's file and starts using them.  Without an old name it
// adds a new driver.  If anything is wrong the old one keeps running as it was.
func save_driver(kind *driver_kind, old_name string, config any) (string, error) {
	driver_change_mutex.Lock()
	defer driver_change_mutex.Unlock()

	d, err := kind.New(config)
	if err != nil {
		return "", err
	}
	name := d.Name()
	old, changing := get_driver(old_name)
	if old_name != "" && !changing {
		return "", fmt.Errorf("There is no driver called %s any more.", old_name)
	}
	if name != old_name {
		if !driver_name_re.MatchString(name) {
			return "", errors.New("Driver names can have letters, numbers, spaces, - and _, up to 50 of them.")
		}
		if _, taken := get_driver(name); taken {
			return "", fmt.Errorf("There is already a driver called %s.", name)
		}
	}

	data, err := json.MarshalIndent(d.Config(), "", "    ")
	if err != nil {
		return "", err
	}
	file := old.file
	if changing {
		err = replace_file(file, data)
	} else {
		file, err = new_driver_file(kind, name, data)
	}
	if err != nil {
		return "", fmt.Errorf("Could not save the settings: %w", err)
	}

	if changing {
		if err := old.Stop(); err != nil {
			log.Printf("problem stopping driver %s: %v", old_name, err)
		}
		if t, ok := d.(interface{ TakeOver(old any) }); ok {
			t.TakeOver(old.Driver)
		}
	}
	err = d.Start()
	drivers_mutex.Lock()
	delete(drivers, old_name)
	drivers[name] = loaded_driver{d, kind, file}
	drivers_mutex.Unlock()
	log.Printf("driver %s saved in %s", name, file)
	if err != nil {
		return name, fmt.Errorf("The settings were saved, but the driver did not start: %w", err)
	}
	return name, nil
}

func new_driver_file(kind *driver_kind, name string, data []byte) (string, error) {
	dir := filepath.Join(*configDir, kind.Dir)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	base := strings.ReplaceAll(name, " ", "_")
	for i := 1; ; i++ {
		file := filepath.Join(dir, base+".json")
		if i > 1 {
			file = filepath.Join(dir, fmt.Sprintf("%s_%d.json", base, i))
		}
		f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if errors.Is(err, fs.ErrExist) && i < 100 {
			continue // left by a driver that was renamed or couldn't be loaded
		}
		if err != nil {
			return "", err
		}
		_, err = f.Write(data)
		if err = errors.Join(err, f.Close()); err != nil {
			os.Remove(file)
			return "", err
		}
		return file, nil
	}
}
