package db

import (
	"encoding/json"
	"time"
)

// MarshalJSON gives a draw the shape the wheel API serves (WheelDraw JSON in
// the wheel contract), so a draw embedded in a cron run or a trigger action
// outcome reads the same as one from /v1/wheels/{id}/draws.
func (d WheelDraw) MarshalJSON() ([]byte, error) {
	var messageID *int64
	if d.MessageID != 0 {
		id := d.MessageID
		messageID = &id
	}
	return json.Marshal(struct {
		ID        int64     `json:"id"`
		WheelID   string    `json:"wheel_id"`
		WheelName string    `json:"wheel_name"`
		EntryID   int64     `json:"entry_id"`
		EntryText string    `json:"entry_text"`
		Subject   string    `json:"entry_subject"`
		Revision  int64     `json:"revision"`
		Recipient string    `json:"recipient"`
		Source    string    `json:"source"`
		SourceID  string    `json:"source_id"`
		MessageID *int64    `json:"message_id"`
		DrawnAt   time.Time `json:"drawn_at"`
	}{d.ID, d.WheelID, d.WheelName, d.EntryID, d.EntryText, d.Subject, d.Revision, d.Recipient,
		d.Source, d.SourceID, messageID, d.DrawnAt})
}
