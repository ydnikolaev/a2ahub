package notification

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ReadAppStatus fills item from one `A2ANotifier --status` run: its stdout, the
// run's error and the version of the running CLI. The app exits 3 on a CLI
// version mismatch and still prints its whole document, so a non-zero exit with
// a document is an answer. A timeout or a signal has no positive exit code and
// is not one.
func ReadAppStatus(item *ComponentHealth, raw []byte, runErr error, cliVersion string) {
	var doc struct {
		ProductVersion  string `json:"product_version"`
		ProtocolVersion int    `json:"protocol_version"`
		Permission      string `json:"permission"`
		LoginItem       string `json:"login_item"`
		CLIPath         string `json:"cli_path"`
		CLIVersion      string `json:"cli_version"`
		CLIHandshake    string `json:"cli_handshake"`
	}
	decoded := json.Unmarshal(raw, &doc) == nil
	var exit interface{ ExitCode() int }
	exited := errors.As(runErr, &exit) && exit.ExitCode() > 0
	if runErr != nil && (!exited || !decoded || doc.CLIHandshake == "") {
		item.Handshake, item.Detail = "failed", runErr.Error()
		return
	}
	if !decoded {
		return
	}
	item.Version = doc.ProductVersion
	item.Protocol = doc.ProtocolVersion
	item.Permission = doc.Permission
	item.LoginItem = doc.LoginItem
	item.Handshake = doc.CLIHandshake
	switch {
	case doc.CLIHandshake == "mismatch":
		item.Detail = appMismatch(doc.CLIPath, plain(doc.CLIVersion), plain(cliVersion))
	case runErr != nil:
		item.Handshake, item.Detail = "failed", runErr.Error()
	}
}

func appMismatch(cliPath, configured, running string) string {
	if configured == running {
		return fmt.Sprintf("the macOS companion is configured for a2a %s, the version running, but %s did not answer with it; %s",
			configured, cliPath, repair("macos"))
	}
	return fmt.Sprintf("the macOS companion is configured for a2a %s, but a2a %s is running; %s",
		configured, running, repair("macos"))
}

// MacInstalled is the result of a macOS install that ran to its end. previous is
// the path of the app kept from before, empty when there was none; report is what
// `A2ANotifier --install` printed. The app starts after a restart only with its
// login item enabled, so any other answer asks the person to enable it.
func MacInstalled(status, previous string, report []byte) ChannelResult {
	result := ChannelResult{Channel: ChannelMacOS, Status: status}
	if previous != "" {
		result.Reason = "previous signed app retained at " + previous
	}
	var doc struct {
		LoginItem string `json:"login_item"`
	}
	if json.Unmarshal(report, &doc) != nil || doc.LoginItem == "" {
		doc.LoginItem = "unknown"
	}
	if doc.LoginItem == "enabled" {
		return result
	}
	if result.Reason != "" {
		result.Reason += "; "
	}
	result.Status = "approval-required"
	result.Reason += fmt.Sprintf("the app is installed, but its login item is not enabled (login_item=%s), "+
		"so it will not start after a restart; turn A2A Notifier on under System Settings > General > "+
		"Login Items, adding ~/Applications/A2A Notifier.app if it is not listed, then check with `a2a doctor`",
		doc.LoginItem)
	return result
}

// ExtensionMismatch is the Detail of a VS Code extension built for another
// version than the running CLI. profile and codePath are the ones a managed
// install recorded, empty otherwise.
func ExtensionMismatch(profile, codePath, extensionVersion, cliVersion string) string {
	var flags string
	if profile != "" {
		flags += " --profile " + quote(profile)
	}
	if codePath != "" {
		flags += " --code " + quote(codePath)
	}
	return fmt.Sprintf("the VS Code extension is built for a2a %s, but a2a %s is running; %s",
		plain(extensionVersion), plain(cliVersion), repair("vscode"+flags))
}

// repair names the install verb `a2a update` runs for a managed component.
// --project defaults to the working directory, so no path is spelled out.
func repair(channelAndFlags string) string {
	return "run `a2a notifications install --channel " + channelAndFlags + "` from the project root to repair it"
}

func plain(version string) string { return strings.TrimPrefix(version, "v") }

func quote(value string) string { return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'" }

// HealthReport is one "channel: detail" line per installed component with a detail.
func HealthReport(components []ComponentHealth) string {
	var out strings.Builder
	for _, component := range components {
		if component.Installed && component.Detail != "" {
			out.WriteString(string(component.Channel) + ": " + component.Detail + "\n")
		}
	}
	return out.String()
}
