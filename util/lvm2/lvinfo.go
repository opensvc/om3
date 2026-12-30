package lvm2

type (
	// LVSummary represents a summary of logical volumes
	LVSummary struct {
		Activated int
		Total     int

		// Inactive are the names of the volumes not activated.
		Inactive []string
	}
)
