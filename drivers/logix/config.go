package logix

import "time"

type LogixConfig struct {
	DriverName string        `json:"drivername"`
	Rate       time.Duration `json:"rate"`
	IP         string        `json:"ip"`
	Path       string        `json:"path"`
}
