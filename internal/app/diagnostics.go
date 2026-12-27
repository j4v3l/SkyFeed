package app

import "encoding/json"

// JSON diagnostics only accept fixed check names and codes. Configuration
// errors, source payloads and receiver metadata stay out of the report.
type diagnosticCheck struct {
	Name     string `json:"name"`
	Severity string `json:"severity"`
	Code     string `json:"code"`
}

type diagnosticReport struct {
	APIVersion int               `json:"api_version"`
	Checks     []diagnosticCheck `json:"checks"`
}

func (report *diagnosticReport) add(name, code string) {
	severity := "ok"
	if code != "ok" {
		severity = "error"
	}
	report.Checks = append(report.Checks, diagnosticCheck{Name: name, Severity: severity, Code: code})
}

func (cli CLI) writeReport(report diagnosticReport, exit int) int {
	report.APIVersion = 1
	if err := json.NewEncoder(cli.Stdout).Encode(report); err != nil {
		return ExitRuntime
	}
	return exit
}

func (cli CLI) writeCheck(name, code string, exit int) int {
	var report diagnosticReport
	report.add(name, code)
	return cli.writeReport(report, exit)
}
