package control

// StartButton is the button of one Telegram message that starts a helper, and
// what it was offered for: a tap counts only with this record, so only on the
// message that engine sent, for the generation it shows.
type StartButton struct {
	Message      int64  `json:"message"`
	Intervention string `json:"intervention"`
	Generation   string `json:"generation"`
}

// AssistCard is the Telegram message that follows one helper from its request
// to its end. It holds the way in and the way to close it, so what becomes of
// the message it was asked from does not matter.
type AssistCard struct {
	// ID is the helper's.
	ID string `json:"id"`
	// Chat is where Message is, which is zero until it is sent. Text and Links are what it shows, the
	// addresses of its buttons a line each.
	Chat    int64  `json:"chat,omitempty"`
	Message int64  `json:"message,omitempty"`
	Text    string `json:"text,omitempty"`
	Links   string `json:"links,omitempty"`
	// Plain is whether Telegram refused a button to its address, which then
	// stands in the text.
	Plain bool `json:"plain,omitempty"`
	// Settled is whether the message says that the helper ended.
	Settled bool `json:"settled,omitempty"`
}

const telegramAssistSchema = "CREATE TABLE IF NOT EXISTS telegram_starts (message INTEGER PRIMARY KEY, data TEXT NOT NULL);\n" +
	"CREATE TABLE IF NOT EXISTS telegram_assists (id TEXT PRIMARY KEY, data TEXT NOT NULL) WITHOUT ROWID;\n"

// StartButtons are the buttons that count, by message.
func (t *Tx) StartButtons() []StartButton {
	return fetchAll[StartButton](t, "SELECT data FROM telegram_starts ORDER BY message")
}

// StartButton is the one that message holds.
func (t *Tx) StartButton(message int64) (StartButton, bool) {
	return fetch[StartButton](t, "SELECT data FROM telegram_starts WHERE message=?", message)
}

// SaveStartButton records b in place of its message's last.
func (t *Tx) SaveStartButton(b StartButton) {
	t.exec("INSERT OR REPLACE INTO telegram_starts(message,data) VALUES(?,?)", b.Message, t.encode(b))
}

// DropStartButton has message's button count no more.
func (t *Tx) DropStartButton(message int64) {
	t.exec("DELETE FROM telegram_starts WHERE message=?", message)
}

// AssistCards are the helpers' messages, by helper.
func (t *Tx) AssistCards() []AssistCard {
	return fetchAll[AssistCard](t, "SELECT data FROM telegram_assists ORDER BY id")
}

// SaveAssistCard records c in place of its helper's last.
func (t *Tx) SaveAssistCard(c AssistCard) {
	t.exec("INSERT OR REPLACE INTO telegram_assists(id,data) VALUES(?,?)", c.ID, t.encode(c))
}

// DropAssistCard forgets the message of the helper with this ID.
func (t *Tx) DropAssistCard(id string) {
	t.exec("DELETE FROM telegram_assists WHERE id=?", id)
}
