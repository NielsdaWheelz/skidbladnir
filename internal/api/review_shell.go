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
