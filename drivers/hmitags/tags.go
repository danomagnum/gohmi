package hmitags

import (
	"maps"
	"sync"
)

type TagStore struct {
	config TagConfig
	m      sync.RWMutex
	data   map[string]any
}

func NewTagStore(config TagConfig) *TagStore {
	ts := &TagStore{config: config, data: make(map[string]any)}
	maps.Copy(ts.data, config.Tags)
	return ts
}

// Config returns a copy of the settings.  Values written since the start aren't part of those.
func (ts *TagStore) Config() any {
	config := ts.config
	config.Tags = maps.Clone(config.Tags)
	return &config
}

// TakeOver keeps the current values when this replaces another tag store.
func (ts *TagStore) TakeOver(old any) {
	from, ok := old.(*TagStore)
	if !ok {
		return
	}
	from.m.RLock()
	defer from.m.RUnlock()
	ts.m.Lock()
	defer ts.m.Unlock()
	maps.Copy(ts.data, from.data)
}

func (ts *TagStore) Read(key string) (any, error) {
	ts.m.RLock()
	defer ts.m.RUnlock()
	val, ok := ts.data[key]
	if !ok {
		return nil, ErrTagNotFound{key: key}
	}
	return val, nil
}

func (ts *TagStore) Write(key string, value string) error {
	//todo: convert value to the proper type
	ts.m.Lock()
	defer ts.m.Unlock()
	ts.data[key] = value
	return nil
}

func (ts *TagStore) Start() error {
	return nil
}
func (ts *TagStore) Stop() error {
	return nil
}
func (ts *TagStore) Status() string {
	return "ok"
}
func (ts *TagStore) Name() string {
	return ts.config.DriverName
}
