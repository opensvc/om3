package node

// PeerCompat is the level of the format of the data a peer says in the
// header of its hb messages, and whether this node ignores the body of its
// messages for being of another level than DataCompat: the data of an
// ignored peer this node holds is the last it applied, frozen.
type PeerCompat struct {
	DataCompat uint64 `json:"data_compat" yaml:"data_compat"`
	IsIgnored  bool   `json:"is_ignored" yaml:"is_ignored"`
}

func (t *PeerCompat) DeepCopy() *PeerCompat {
	v := *t
	return &v
}
