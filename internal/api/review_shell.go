package api

// ReviewShellCommand binds a finished assistant fence to its current checkout.
type ReviewShellCommand struct {
	Turn     string `json:"turn"`
	Item     string `json:"item"`
	ID       string `json:"id"`
	Command  string `json:"command"`
	Checkout string `json:"checkout"`
}

type ReviewShellRun struct {
	Target ReviewTarget       `json:"target"`
	Epoch  string             `json:"epoch"`
	Block  ReviewShellCommand `json:"block"`
}

// ReviewedShell pins the displayed offer and its exact live source.
type ReviewedShell struct {
	Source LiveTarget     `json:"source" required:"true"`
	Run    ReviewShellRun `json:"run" required:"true"`
}

type ReviewedShellReceipt struct {
	Operation  OperationKey            `json:"operation" required:"true"`
	Birth      *LifecycleLaunchReceipt `json:"birth,omitempty"`
	Input      string                  `json:"input" required:"true"`
	Reason     string                  `json:"reason,omitempty"`
	Historical bool                    `json:"historical,omitempty"`
	Paused     bool                    `json:"paused,omitempty"`
}
