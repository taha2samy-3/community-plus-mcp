package tools

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	mcp "github.com/SigNoz/signoz-mcp-server/internal/mcpcontract"
)

const collectorTokenPlaceholder = "CLUSTER_TOKEN"

var (
	collectorPlatforms = []string{"kubernetes", "linux", "docker", "windows", "own"}
	collectorAccess    = []string{"machine", "network", "containers"}
)

func (h *Handler) RegisterCollectorInstallHandler(s *mcp.Server) {
	h.addTool(s, mcp.NewTool("signoz_get_collector_install_command", "Get a collector install command",
		withReadOnlyToolAnnotations(), mcp.WithString("searchContext", mcp.Description(searchContextParamDescription)),
		mcp.WithString("platform", mcp.Required(), mcp.Enum(collectorPlatforms...), mcp.Description("Where the collector runs. own returns config parts for a collector that the user runs and SigNoz only watches.")),
		mcp.WithString("signozUrl", mcp.Description("SigNoz URL that the new machine reaches. Defaults to the URL of this connection. Set it when that is localhost or an internal name.")),
		mcp.WithString("access", mcp.Enum(collectorAccess...), mcp.DefaultString("machine"), mcp.Description("linux, docker, windows: who can send data to the collector. machine: apps on the same machine. network: other machines too. containers: docker only, without open ports.")),
		mcp.WithString("onlyThisMachine", boolOrStringType(), mcp.Description("linux, docker, windows: true when another machine of the cluster already reads the sources with an address, such as Prometheus endpoints. Otherwise both store the same data. Defaults to false.")),
		mcp.WithString("readHost", boolOrStringType(), mcp.Description("docker: true lets the container read the metrics and log files of the machine. Defaults to false.")),
		mcp.WithDescription("Return the command that installs a managed OpenTelemetry Collector and connects it to a cluster. It runs nothing. Replace "+collectorTokenPlaceholder+" with the token from signoz_create_collector_cluster or signoz_rotate_collector_cluster_token. Check the outcome with signoz_get_collector_cluster. Needs SigNoz Community Plus."),
	), h.handleGetCollectorInstallCommand)
}

func (h *Handler) handleGetCollectorInstallCommand(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	if failure := managementFields(args, "platform", "signozUrl", "access", "onlyThisMachine", "readHost"); failure != nil {
		return failure, nil
	}
	platform, _ := args["platform"].(string)
	if !slices.Contains(collectorPlatforms, platform) {
		return validationErrorf("platform", "choose %s", strings.Join(collectorPlatforms, ", ")), nil
	}
	address, failure := optionalStringArg(args, "signozUrl")
	if failure != nil {
		return failure, nil
	}
	if address == "" {
		if _, address, failure = h.getResourceClient(ctx); failure != nil {
			return failure, nil
		}
	}
	// The address goes into a shell command between single quotes.
	parsed, err := url.Parse(strings.TrimRight(strings.TrimSpace(address), "/"))
	if err != nil || parsed.Host == "" || parsed.Scheme != "http" && parsed.Scheme != "https" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.Fragment != "" || strings.ContainsAny(address, "'\"`$\\ \t\r\n") {
		return validationError("signozUrl", "use an http:// or https:// URL without a login, query or quotes"), nil
	}
	access, failure := optionalStringArg(args, "access")
	if failure != nil {
		return failure, nil
	}
	if access == "" {
		access = collectorAccess[0]
	}
	if !slices.Contains(collectorAccess, access) || access == "containers" && platform != "docker" {
		return validationError("access", "choose machine or network, or containers for docker"), nil
	}
	onlyThisMachine, _, err := parseBoolArg(args, "onlyThisMachine")
	if err != nil {
		return validationResult(err.Error()), nil
	}
	readHost, _, err := parseBoolArg(args, "readHost")
	if err != nil {
		return validationResult(err.Error()), nil
	}

	query := url.Values{"platform": {platform}, "url": {parsed.String()}}
	if platform != "kubernetes" && platform != "own" {
		query.Set("role", "standalone")
		if onlyThisMachine {
			query.Set("role", "machine")
		}
		query.Set("access", access)
	}
	if platform == "docker" && readHost {
		query.Set("host", "true")
	}
	install := parsed.String() + "/api/v1/collectors/opamp/install?" + query.Encode()
	download := fmt.Sprintf("curl -fsSL -H 'Authorization: Bearer %s' '%s'", collectorTokenPlaceholder, install)
	command, runIn := "", ""
	switch platform {
	case "kubernetes":
		command, runIn = download+" | kubectl apply -f -", "a shell where kubectl reaches the cluster"
	case "linux":
		command, runIn = download+" | sudo sh", "the machine, which needs systemd"
	case "docker":
		command, runIn = download+" | sh", "a machine with Docker Compose"
	case "windows":
		command, runIn = fmt.Sprintf("iex (irm -Headers @{Authorization='Bearer %s'} '%s')", collectorTokenPlaceholder, install), "PowerShell as administrator"
	case "own":
		command, runIn = download+" -o signoz-collector.yaml", "any shell. Add the parts of the file to the collector config"
	}
	var notes []string
	if host := parsed.Hostname(); host == "localhost" || host == "127.0.0.1" || host == "::1" {
		notes = append(notes, "The URL is local, so a collector on another machine or in a container cannot reach it. Set signozUrl to an address that it reaches.")
	}
	return collectorResultOf(map[string]any{"command": command, "runIn": runIn}, notes...), nil
}
