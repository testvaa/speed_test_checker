package main

import "testing"

// TestStoreAppName — разбор путей Store-приложений и отказ для обычных.
func TestStoreAppName(t *testing.T) {
	cases := []struct {
		path string
		want string
	}{
		{"C:\\Program Files\\WindowsApps\\Microsoft.WindowsCalculator_11.2401.0.0_x64__8wekyb3d8bbwe\\Calculator.exe", "Microsoft.WindowsCalculator"},
		{"C:\\Program Files\\WindowsApps\\Some_App.Name_2.3.4.0_x86__pub123\\app.exe", "Some_App.Name"},
		{"C:\\Program Files\\WindowsApps\\Vendor.App_1.0.0.0_arm64__pub\\x\\y.exe", "Vendor.App"},
		{"c:\\program files\\windowsapps\\lower.case.app_10.0.1.0_neutral__pub\\a.exe", "lower.case.app"},
		// имя пакета с подчёркиваниями — сохраняется целиком
		{"C:\\Program Files\\WindowsApps\\A_B_1.2.3.4_x64__pub\\a.exe", "A_B"},
		// не Store
		{"C:\\Windows\\System32\\svchost.exe", ""},
		{"C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe", ""},
		// пакет без версии
		{"C:\\Program Files\\WindowsApps\\NoVersion_x64__pub\\a.exe", ""},
		{"C:\\Program Files\\WindowsApps\\NoVersion2_one_x64__pub\\a.exe", ""},
	}
	for _, c := range cases {
		if got := storeAppName(c.path); got != c.want {
			t.Errorf("storeAppName(%q) = %q, хочу %q", c.path, got, c.want)
		}
	}
}

// TestPortServiceName — подписи известных портов и пустота для остальных.
func TestPortServiceName(t *testing.T) {
	for port, want := range map[int]string{
		53: "DNS", 80: "HTTP", 443: "HTTPS", 853: "DoT", 3389: "RDP",
		1234: "", 8080: "HTTP-alt", 44300: "",
	} {
		if got := portServiceName(port); got != want {
			t.Errorf("portServiceName(%d) = %q, хочу %q", port, got, want)
		}
	}
}

// TestJoinSvc — ограничение списка служб до четырёх с «+N».
func TestJoinSvc(t *testing.T) {
	if got := joinSvc([]string{"A", "B"}); got != "A, B" {
		t.Errorf("joinSvc(2) = %q", got)
	}
	if got := joinSvc([]string{"A", "B", "C", "D"}); got != "A, B, C, D" {
		t.Errorf("joinSvc(4) = %q", got)
	}
	if got := joinSvc([]string{"A", "B", "C", "D", "E", "F"}); got != "A, B, C, D +2" {
		t.Errorf("joinSvc(6) = %q", got)
	}
}

// TestIsVersionStr — версии пакетов из цифр и точек.
func TestIsVersionStr(t *testing.T) {
	for s, want := range map[string]bool{
		"1.2.3.4": true, "11.2401.0.0": true, "0": true, "": false,
		"1..2": false, "1a.2": false, "v1.2": false, ".5": false,
	} {
		if got := isVersionStr(s); got != want {
			t.Errorf("isVersionStr(%q) = %v, хочу %v", s, got, want)
		}
	}
}
