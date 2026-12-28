package hmitags

type TagConfig struct {
	DriverName string         `json:"drivername"`
	Tags       map[string]any `json:"tags,omitempty"` // the values tags start with
}
