package manifest

import (
	"embed"

	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/util/converters"
)

//go:embed text
var fs embed.FS

// The triggers of a resource are read in its section alone: the ones set in
// the DEFAULT section are the triggers of the object, run once around the
// action of the instance, as in v2. Inherited, they ran once for every
// resource setting none of its own.
var (
	KWBlockingPostProvision = keywords.Keyword{
		Attr:     "BlockingPostProvision",
		Option:   "blocking_post_provision",
		Inherit:  keywords.InheritLeaf,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/blocking_post_provision"),
		Group:    GroupTriggers.ID,
	}

	KWBlockingPostRun = keywords.Keyword{
		Attr:     "BlockingPostRun",
		Option:   "blocking_post_run",
		Inherit:  keywords.InheritLeaf,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/blocking_post_run"),
		Group:    GroupTriggers.ID,
	}

	KWBlockingPostStart = keywords.Keyword{
		Attr:     "BlockingPostStart",
		Option:   "blocking_post_start",
		Inherit:  keywords.InheritLeaf,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/blocking_post_start"),
		Group:    GroupTriggers.ID,
	}

	KWBlockingPostStop = keywords.Keyword{
		Attr:     "BlockingPostStop",
		Option:   "blocking_post_stop",
		Inherit:  keywords.InheritLeaf,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/blocking_post_stop"),
		Group:    GroupTriggers.ID,
	}

	KWBlockingPostUnprovision = keywords.Keyword{
		Attr:     "BlockingPostUnprovision",
		Option:   "blocking_post_unprovision",
		Inherit:  keywords.InheritLeaf,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/blocking_post_unprovision"),
		Group:    GroupTriggers.ID,
	}

	KWBlockingPreProvision = keywords.Keyword{
		Attr:     "BlockingPreProvision",
		Option:   "blocking_pre_provision",
		Inherit:  keywords.InheritLeaf,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/blocking_pre_provision"),
		Group:    GroupTriggers.ID,
	}

	KWBlockingPreRun = keywords.Keyword{
		Attr:     "BlockingPreRun",
		Option:   "blocking_pre_run",
		Inherit:  keywords.InheritLeaf,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/blocking_pre_run"),
		Group:    GroupTriggers.ID,
	}

	KWBlockingPreStart = keywords.Keyword{
		Attr:     "BlockingPreStart",
		Option:   "blocking_pre_start",
		Inherit:  keywords.InheritLeaf,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/blocking_pre_start"),
		Group:    GroupTriggers.ID,
	}

	KWBlockingPreStop = keywords.Keyword{
		Attr:     "BlockingPreStop",
		Option:   "blocking_pre_stop",
		Inherit:  keywords.InheritLeaf,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/blocking_pre_stop"),
		Group:    GroupTriggers.ID,
	}

	KWBlockingPreUnprovision = keywords.Keyword{
		Attr:     "BlockingPreUnprovision",
		Option:   "blocking_pre_unprovision",
		Inherit:  keywords.InheritLeaf,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/blocking_pre_unprovision"),
		Group:    GroupTriggers.ID,
	}

	KWDisable = keywords.Keyword{
		Attr:      "Disable",
		Converter: converters.Bool,
		Option:    "disable",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/disable"),
		Group:     GroupAvailability.ID,
	}

	KWEnableProvision = keywords.Keyword{
		Attr:      "EnableProvision",
		Converter: converters.Bool,
		Default:   "true",
		Option:    "provision",
		Text:      keywords.NewText(fs, "text/kw/provision"),
		Group:     GroupProvisioning.ID,
	}

	KWEnableUnprovision = keywords.Keyword{
		Attr:      "EnableUnprovision",
		Converter: converters.Bool,
		Default:   "true",
		Option:    "unprovision",
		Text:      keywords.NewText(fs, "text/kw/unprovision"),
		Group:     GroupProvisioning.ID,
	}

	KWEncap = keywords.Keyword{
		Attr:      "Encap",
		Converter: converters.Bool,
		Option:    "encap",
		Text:      keywords.NewText(fs, "text/kw/encap"),
		Group:     GroupEncap.ID,
	}

	KWMonitor = keywords.Keyword{
		Attr:      "Monitor",
		Converter: converters.Bool,
		Option:    "monitor",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/monitor"),
		Group:     GroupMonitoring.ID,
	}

	KWOptional = keywords.Keyword{
		Attr:      "Optional",
		Converter: converters.Bool,
		Inherit:   keywords.InheritHead2Leaf,
		Option:    "optional",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/optional"),
		Group:     GroupAvailability.ID,
	}

	KWPostProvision = keywords.Keyword{
		Attr:     "PostProvision",
		Option:   "post_provision",
		Inherit:  keywords.InheritLeaf,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/post_provision"),
		Group:    GroupTriggers.ID,
	}

	KWPostRun = keywords.Keyword{
		Attr:     "PostRun",
		Option:   "post_run",
		Inherit:  keywords.InheritLeaf,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/post_run"),
		Group:    GroupTriggers.ID,
	}

	KWPostStart = keywords.Keyword{
		Attr:     "PostStart",
		Option:   "post_start",
		Inherit:  keywords.InheritLeaf,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/post_start"),
		Group:    GroupTriggers.ID,
	}

	KWPostStop = keywords.Keyword{
		Attr:     "PostStop",
		Option:   "post_stop",
		Inherit:  keywords.InheritLeaf,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/post_stop"),
		Group:    GroupTriggers.ID,
	}

	KWPostUnprovision = keywords.Keyword{
		Attr:     "PostUnprovision",
		Option:   "post_unprovision",
		Inherit:  keywords.InheritLeaf,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/post_unprovision"),
		Group:    GroupTriggers.ID,
	}

	KWPreProvision = keywords.Keyword{
		Attr:     "PreProvision",
		Option:   "pre_provision",
		Inherit:  keywords.InheritLeaf,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/pre_provision"),
		Group:    GroupTriggers.ID,
	}

	KWPreRun = keywords.Keyword{
		Attr:     "PreRun",
		Option:   "pre_run",
		Inherit:  keywords.InheritLeaf,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/pre_run"),
		Group:    GroupTriggers.ID,
	}

	KWPreStart = keywords.Keyword{
		Attr:     "PreStart",
		Option:   "pre_start",
		Inherit:  keywords.InheritLeaf,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/pre_start"),
		Group:    GroupTriggers.ID,
	}

	KWPreStop = keywords.Keyword{
		Attr:     "PreStop",
		Option:   "pre_stop",
		Inherit:  keywords.InheritLeaf,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/pre_stop"),
		Group:    GroupTriggers.ID,
	}

	KWPreUnprovision = keywords.Keyword{
		Attr:     "PreUnprovision",
		Option:   "pre_unprovision",
		Inherit:  keywords.InheritLeaf,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/pre_unprovision"),
		Group:    GroupTriggers.ID,
	}

	KWProvisionRequires = keywords.Keyword{
		Attr:       "ProvisionRequires",
		Example:    "ip#0 fs#0(down,stdby down)",
		Option:     "provision_requires",
		References: &keywords.References{Shape: keywords.ReferencesRequires},
		Text:       keywords.NewText(fs, "text/kw/provision_requires"),
		Group:      GroupRequirements.ID,
	}

	KWRestart = keywords.Keyword{
		Attr:      "Restart.Count",
		Default:   "0",
		Converter: converters.Int,
		Option:    "restart",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/restart"),
		Group:     GroupMonitoring.ID,
	}

	KWRestartDelay = keywords.Keyword{
		Attr:      "Restart.Delay",
		Converter: converters.Duration,
		Default:   "500ms",
		Option:    "restart_delay",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/restart_delay"),
		Group:     GroupMonitoring.ID,
	}

	KWRunRequires = keywords.Keyword{
		Attr:       "RunRequires",
		Example:    "ip#0 fs#0(down,stdby down)",
		Option:     "run_requires",
		References: &keywords.References{Shape: keywords.ReferencesRequires},
		Text:       keywords.NewText(fs, "text/kw/run_requires"),
		Group:      GroupRequirements.ID,
	}

	KWSCSIPersistentReservationEnabled = keywords.Keyword{
		Attr:      "SCSIPersistentReservation.Enabled",
		Converter: converters.Bool,
		Option:    "scsireserv",
		Text:      keywords.NewText(fs, "text/kw/scsireserv"),
		Group:     GroupReservation.ID,
	}

	KWSCSIPersistentReservationKey = keywords.Keyword{
		Attr:     "SCSIPersistentReservation.Key",
		Option:   "prkey",
		Scopable: true,
		Default:  "{node.node.prkey}",
		Text:     keywords.NewText(fs, "text/kw/prkey"),
		Group:    GroupReservation.ID,
	}

	KWSCSIPersistentReservationNoPreemptAbort = keywords.Keyword{
		Attr:      "SCSIPersistentReservation.NoPreemptAbort",
		Converter: converters.Bool,
		Option:    "no_preempt_abort",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/no_preempt_abort"),
		Group:     GroupReservation.ID,
	}

	KWShared = keywords.Keyword{
		Attr:      "Shared",
		Converter: converters.Bool,
		Option:    "shared",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/shared"),
		Group:     GroupProvisioning.ID,
	}

	KWStandby = keywords.Keyword{
		Attr:        "Standby",
		Converter:   converters.Bool,
		Option:      "standby",
		Scopable:    true,
		Text:        keywords.NewText(fs, "text/kw/standby"),
		DefaultText: keywords.NewText(fs, "text/kw/standby.default"),
		Group:       GroupAvailability.ID,
	}

	KWStartRequires = keywords.Keyword{
		Attr:       "StartRequires",
		Example:    "ip#0 fs#0(down,stdby down)",
		Option:     "start_requires",
		References: &keywords.References{Shape: keywords.ReferencesRequires},
		Text:       keywords.NewText(fs, "text/kw/start_requires"),
		Group:      GroupRequirements.ID,
	}

	KWStopRequires = keywords.Keyword{
		Attr:       "StopRequires",
		Example:    "ip#0 fs#0(down,stdby down)",
		Option:     "stop_requires",
		References: &keywords.References{Shape: keywords.ReferencesRequires},
		Text:       keywords.NewText(fs, "text/kw/stop_requires"),
		Group:      GroupRequirements.ID,
	}

	KWSubset = keywords.Keyword{
		Attr:     "Subset",
		Option:   "subset",
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/subset"),
		Group:    GroupSelection.ID,
	}

	// KWUpdateRequires gates the update and full actions. It is named
	// after the update, the action a sync is scheduled for. The aliases
	// are its v3 name before, and the v2 names of the actions it gates.
	KWUpdateRequires = keywords.Keyword{
		Aliases:    []string{"sync_requires", "sync_update_requires", "sync_nodes_requires", "sync_drp_requires"},
		Attr:       "UpdateRequires",
		Example:    "ip#0 fs#0(down,stdby down)",
		Option:     "update_requires",
		References: &keywords.References{Shape: keywords.ReferencesRequires},
		Text:       keywords.NewText(fs, "text/kw/update_requires"),
		Group:      GroupRequirements.ID,
	}

	KWTags = keywords.Keyword{
		Attr:      "Tags",
		Converter: converters.Set,
		Option:    "tags",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/tags"),
		Group:     GroupSelection.ID,
	}

	KWUnprovisionRequires = keywords.Keyword{
		Attr:       "UnprovisionRequires",
		Example:    "ip#0 fs#0(down,stdby down)",
		Option:     "unprovision_requires",
		References: &keywords.References{Shape: keywords.ReferencesRequires},
		Text:       keywords.NewText(fs, "text/kw/unprovision_requires"),
		Group:      GroupRequirements.ID,
	}

	SCSIPersistentReservationKeywords = []*keywords.Keyword{
		&KWSCSIPersistentReservationEnabled,
		&KWSCSIPersistentReservationKey,
		&KWSCSIPersistentReservationNoPreemptAbort,
	}

	starterKeywords = []*keywords.Keyword{
		&KWBlockingPostStart,
		&KWBlockingPreStart,
		&KWPostStart,
		&KWPreStart,
		&KWRestart,
		&KWRestartDelay,
		&KWStartRequires,
	}

	stopperKeywords = []*keywords.Keyword{
		&KWBlockingPostStop,
		&KWBlockingPreStop,
		&KWPostStop,
		&KWPreStop,
		&KWStopRequires,
	}

	provisionerKeywords = []*keywords.Keyword{
		&KWBlockingPostProvision,
		&KWBlockingPreProvision,
		&KWEnableProvision,
		&KWPostProvision,
		&KWPreProvision,
		&KWProvisionRequires,
	}

	unprovisionerKeywords = []*keywords.Keyword{
		&KWBlockingPostUnprovision,
		&KWBlockingPreUnprovision,
		&KWEnableUnprovision,
		&KWPostUnprovision,
		&KWPreUnprovision,
		&KWUnprovisionRequires,
	}

	syncerKeywords = []*keywords.Keyword{
		&KWOptional,
		&KWUpdateRequires,
	}

	runnerKeywords = []*keywords.Keyword{
		&KWOptional,
		&KWBlockingPostRun,
		&KWBlockingPreRun,
		&KWPostRun,
		&KWPreRun,
		&KWRunRequires,
	}

	genericKeywords = []*keywords.Keyword{
		&KWDisable,
		&KWEncap,
		&KWMonitor,
		&KWOptional,
		&KWShared,
		&KWStandby,
		&KWSubset,
		&KWTags,
	}
)
