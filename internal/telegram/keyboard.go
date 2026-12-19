package telegram

type Button struct {
	Text string `json:"text"`
	Data string `json:"callback_data"`
}
type Keyboard [][]Button
type Menu struct {
	Text string
	Keys Keyboard
	// A read-only refresh is acknowledged before starting provider I/O.
	QuotaSeq   int64
	ResetTimes bool
}
type Callback struct {
	ID      string
	From    User
	Message *Message
	Data    string
}
