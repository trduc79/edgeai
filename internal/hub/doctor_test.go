package hub

import "testing"

func TestParseRegDword(t *testing.T) {
	cases := []struct {
		in string
		v  int
		ok bool
	}{
		{"HKEY_LOCAL_MACHINE\\SOFTWARE\\Policies\\Microsoft\\Edge\r\n    RemoteDebuggingAllowed    REG_DWORD    0x0\r\n", 0, true},
		{"HKEY_CURRENT_USER\\SOFTWARE\\Policies\\Microsoft\\Edge\r\n    RemoteDebuggingAllowed    REG_DWORD    0x1\r\n", 1, true},
		{"    RemoteDebuggingAllowed    REG_SZ    0\r\n", 0, true},
		{"    OtherValue    REG_DWORD    0x1\r\n", 0, false},
		{"no value here", 0, false},
	}
	for _, c := range cases {
		v, ok := parseRegDword(c.in)
		if v != c.v || ok != c.ok {
			t.Errorf("parseRegDword(%q) = %d,%v, want %d,%v", c.in, v, ok, c.v, c.ok)
		}
	}
}

func TestPolicyTruthy(t *testing.T) {
	cases := []struct {
		in   any
		want bool
	}{
		{true, true}, {false, false},
		{float64(1), true}, {float64(0), false},
		{"1", true}, {"0", false}, {"false", false}, {"", false},
	}
	for _, c := range cases {
		if got := policyTruthy(c.in); got != c.want {
			t.Errorf("policyTruthy(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}
