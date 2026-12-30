package resdisksymsrdfs

import (
	"embed"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/manifest"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/drivers/ressync"
	"github.com/opensvc/om3/v3/util/converters"
)

var (
	drvID = driver.NewID(driver.GroupDisk, "symsrdfs")

	// altDrvID is the name v2 and the releases before 3.0.4 gave the
	// driver, kept for the configurations written with it. om <path>
	// config migrate writes the other.
	altDrvID = driver.NewID(driver.GroupSync, "symsrdfs")

	//go:embed text
	fs embed.FS

	kws = []*keywords.Keyword{
		{
			Attr:     "SymDG",
			Example:  "prod_db1",
			Option:   "symdg",
			Group:    ressync.GroupArray.ID,
			Required: true,
			Scopable: false,
			Text:     keywords.NewText(fs, "text/kw/symdg"),
		},
		{
			Attr:     "SymID",
			Example:  "0000001234",
			Option:   "symid",
			Group:    ressync.GroupArray.ID,
			Required: true,
			Scopable: true,
			Text:     keywords.NewText(fs, "text/kw/symid"),
		},
		{
			Attr:      "RDFG",
			Converter: converters.Int,
			Example:   "5",
			Option:    "rdfg",
			Group:     ressync.GroupArray.ID,
			Scopable:  false,
			Text:      keywords.NewText(fs, "text/kw/rdfg"),
		},
	}
)

// scheduleKeywords returns the keywords of the sync drivers this one has. They
// say what its updates send, which is no copy of the data, and max_delay, which
// nothing reads, is kept for the configurations setting it.
func scheduleKeywords() []*keywords.Keyword {
	schedule := ressync.KWSchedule
	schedule.Text = keywords.NewText(fs, "text/kw/schedule")
	maxDelay := ressync.KWMaxDelay
	maxDelay.Deprecated = "v3.0.4"
	maxDelay.Text = keywords.NewText(fs, "text/kw/max_delay")
	return []*keywords.Keyword{&ressync.KWLog, &maxDelay, &schedule}
}

func init() {
	driver.Register(drvID, New)
	driver.SetDoc(drvID, "Fails over Dell PowerMax SRDF/S replication.")
	driver.RegisterAlias(altDrvID, drvID)
}

func (t *T) DriverID() driver.ID {
	return drvID
}

// Manifest ...
func (t *T) Manifest() *manifest.T {
	m := manifest.New(drvID, t)
	m.Kinds.Or(naming.KindSvc, naming.KindVol)
	m.Add(
		manifest.ContextObjectPath,
		manifest.ContextNodes,
		manifest.ContextDRPNodes,
	)
	m.AddKeywords(scheduleKeywords()...)
	m.AddKeywords(kws...)
	m.AddGroups(ressync.GroupArray, ressync.GroupScheduling, ressync.GroupStatus)
	return m
}
