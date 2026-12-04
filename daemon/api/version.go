package api

import (
	"encoding/json"
	"sync"
)

// Version returns the version of the api the daemon serves, the info.version
// of its spec, read once from the spec embedded at build: the nodes publish
// it, so that a client or a peer knows what api a node speaks. It is empty
// when the embedded spec does not decode, which its tests rule out.
var Version = sync.OnceValue(func() string {
	b, err := GetSpecJSON()
	if err != nil {
		return ""
	}
	var spec struct {
		Info struct {
			Version string `json:"version"`
		} `json:"info"`
	}
	if err := json.Unmarshal(b, &spec); err != nil {
		return ""
	}
	return spec.Info.Version
})
