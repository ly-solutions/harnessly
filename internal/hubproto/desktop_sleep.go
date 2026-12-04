package hubproto

// DeviceSleepMove is an explicit, saved move of a Mac's own chat. The hub gets
// the source machine identity from the signed machine request.
const DeviceSleepMove = "desktop_sleep_move"

type DesktopSleepMoveRequest struct {
	OperationID string `json:"opId,omitempty"`
	Chat        string `json:"convId,omitempty"`
	Target      string `json:"targetMachineId"`
	Provider    string `json:"provider"`
	Profile     string `json:"profile,omitempty"`
	Model       struct {
		ID     string `json:"id"`
		Effort string `json:"effort,omitempty"`
	} `json:"model"`
}
