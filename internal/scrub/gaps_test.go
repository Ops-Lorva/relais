package scrub

import (
	"strings"
	"testing"
)

// TestSecretGaps: base64 values with padding, NHRP and IS-IS passwords,
// credentials in URLs, Authorization headers, mysql's password, Comware's
// group names (the auditor's second pass).
func TestSecretGaps(t *testing.T) {
	s := New()
	for in, want := range map[string]string{
		"user admin group administrators password ciphertext AQBapXYZ==": "user admin group administrators password ciphertext " + Mask,
		"radius-server host 10.0.0.3 key ciphertext AQBa=pABC==":         "radius-server host 10.0.0.3 key ciphertext " + Mask,
		"DB_PASSWORD=dbpw==":                  "DB_PASSWORD=" + Mask,
		" ip nhrp authentication QXnhrp":      " ip nhrp authentication " + Mask,
		" area-password QXarea":               " area-password " + Mask,
		" domain-password QXdom":              " domain-password " + Mask,
		" area-password hmac-md5 QXarea":      " area-password hmac-md5 " + Mask,
		" path ftp://user:QXftp@10.0.0.9/cfg": " path ftp://user:" + Mask + "@10.0.0.9/cfg",
		"https://user:QXurl@example.com/x":    "https://user:" + Mask + "@example.com/x",
		"Authorization: Bearer QXbearer.def":  "Authorization: Bearer " + Mask,
		"authorization: Basic QXbasic==":      "authorization: Basic " + Mask,
		"Authorization: QXraw":                "Authorization: " + Mask,
		"mysql -uroot -pQXmysql":              "mysql -uroot -p" + Mask,
		"mysqldump -h db -pQXmysql x":         "mysqldump -h db -p" + Mask + " x",
		"mysql --password=QXmysql":            "mysql --password=" + Mask,
		"       Group name: QXcomm":           "       Group name: " + Mask,
	} {
		if got := s.Line(in); got != want {
			t.Errorf("Line(%q)\n = %q\nwant %q", in, got, want)
		}
	}
}

// TestCommunityListing: the output of a command listing SNMP communities
// has the first column of every row masked: the community is there, in
// rows the patterns cannot tell from others.
func TestCommunityListing(t *testing.T) {
	for cmd, rows := range map[string][]string{
		"show snmp community":          {"Community            Group / Access      context    acl_filter", "QXcomm               network-operator"},
		"sh snmp comm":                 {"QXcomm               network-operator"},
		"show snmp-server":             {" Community Access", "  QXcomm                        Operator Restricted", "  QXrw  Manager  Unrestricted"},
		"show snmp":                    {"QXcomm               network-operator"},
		"display snmp-agent community": {"   Community name: QXcomm", "       Group name: QXcomm"},
		"dis snmp-agent group":         {"QXcomm  v2c"},
		"show snmp community | i QX":   {"QXcomm  network-operator"},
	} {
		s := New().ForCommand(cmd)
		for _, r := range rows {
			if got := s.Line(r); strings.Contains(got, "QX") {
				t.Errorf("%q: %q -> %q", cmd, r, got)
			}
		}
	}
	// Separator lines stay; another command's rows are untouched.
	s := New().ForCommand("show snmp community")
	if got := s.Line("------------"); got != "------------" {
		t.Errorf("separator: %q", got)
	}
	if got := New().ForCommand("show interfaces status").Line("Gi1/0/1  connected"); got != "Gi1/0/1  connected" {
		t.Errorf("other command: %q", got)
	}
}
