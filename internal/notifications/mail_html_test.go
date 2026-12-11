package notifications

import (
	"regexp"
	"strings"
	"testing"
)

// The formatted mail stays readable when the reader switches or inverts
// to a dark theme: both schemes declared, explicit colours everywhere, a
// bordered card distinct from the page, a solid blue button with white
// text in table markup.
func TestMailHTMLReadableInDarkMode(t *testing.T) {
	h := htmlMail("en", "Title", "Sentence", []Detail{{"Label", "Value"}}, tonInfo, "https://relais.example.test/x", "Open", "After")
	for _, m := range []string{
		`<meta name="color-scheme" content="light dark">`, `<meta name="supported-color-schemes" content="light dark">`,
		`:root{color-scheme:light dark;supported-color-schemes:light dark}`,
		// Page and card: explicit background and text, card border plus the
		// tone's top bar.
		`<body class="fond" bgcolor="#eef0f3" style="margin:0;padding:24px 12px;background:#eef0f3;`, `color:#1f2933"`,
		`class="carte" bgcolor="#ffffff"`, `background:#ffffff;border:1px solid #b8c0ca;border-top:4px solid #3b6fd9`,
		// Dark: page, card, its border and the text change; the button stays.
		`@media (prefers-color-scheme:dark){`, `.fond{background:#0f1216!important;color:#e6e9ed!important}`,
		`.carte{background:#1d232b!important;border-left-color:#5b6675!important;border-right-color:#5b6675!important;border-bottom-color:#5b6675!important}`,
		`.bt{background:#2557c2!important;color:#ffffff!important}`,
		// Outlook.com's dark mode.
		`[data-ogsb] .carte{background:#1d232b!important}`, `[data-ogsc] .tx{color:#e6e9ed!important}`,
		// Bulletproof button.
		`<table role="presentation" cellpadding="0" cellspacing="0" border="0"><tr><td class="bt" align="center" bgcolor="#2557c2" style="border-radius:6px;background:#2557c2;border:1px solid #1b46a3">`,
		`<a class="bt" href="https://relais.example.test/x" style="display:inline-block;padding:10px 18px;border-radius:6px;border:1px solid #2557c2;background:#2557c2;color:#ffffff;`,
	} {
		if !strings.Contains(h, m) {
			t.Errorf("mail without %s", m)
		}
	}
	// No dark fill left on the button, nor a light one in dark mode.
	if regexp.MustCompile(`\.bt\{background:#e6e9ed`).MatchString(h) || strings.Contains(h, "background:#1f2933;color:#ffffff") {
		t.Error("button relies on a dark or light fill")
	}
	// Every text cell carries its colour inline, for the readers without
	// style sheets.
	for _, td := range regexp.MustCompile(`<td class="(tx|mu)[^"]*" style="[^"]*"`).FindAllString(h, -1) {
		if !strings.Contains(td, "color:#") {
			t.Errorf("text cell without a colour: %s", td)
		}
	}
}
