package office

import (
	"fmt"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/policy"
)

// BaseURLVar is the environment variable that points an engine's CLI at
// its model API, "" when sb knows none: the endpoint the policy checks and
// the AI gateway takes over.
func BaseURLVar(kind string) string {
	switch kind {
	case "claude":
		return "ANTHROPIC_BASE_URL"
	case "codex", "opencode", "pi":
		return "OPENAI_BASE_URL"
	}
	return ""
}

// EndpointOf is where an agent's model API is (endpoint.go: the human's
// override, a local model, the engine's own config, the environment).
func EndpointOf(h *hive.Hive, o HireOpts) policy.Endpoint {
	ep, _ := ResolveEndpoint(h, o)
	return ep
}

// checkPolicyLaunch is policy.CheckLaunch with what only office knows:
// folders it may write, its endpoint, and whether the gateway can really
// take over its engine's traffic.
func checkPolicyLaunch(h *hive.Hive, o HireOpts, cwd, mode string) error {
	ep := EndpointOf(h, o)
	if err := policy.CheckLaunch(h, policy.LaunchInfo{Agent: o.Name, Engine: o.Kind, Model: o.Model, Endpoint: ep,
		Cwd: cwd, Folders: extraFolders(h, o), Sandbox: mode}); err != nil {
		return err
	}
	if !GatewayNeeded(h, o, ep) {
		return nil
	}
	// Only pi and claude have their config pinned to the gateway
	// (PinPiGateway, pinClaudeSettings): an endpoint another engine takes
	// from its own config would not follow OPENAI_BASE_URL.
	if _, src := ResolveEndpoint(h, o); src == SrcEngine && o.Kind != "pi" && o.Kind != "claude" {
		return fmt.Errorf("%w: %s needs the AI gateway, but its model endpoint is set in %s's own configuration, which the gateway cannot take over (set it as the office's %s, or exempt the endpoint with gateway_exempt)", policy.ErrRefused, o.Name, o.Kind, BaseURLVar(o.Kind))
	}
	// The gateway sits in front of the API its CLI is pointed at by
	// environment. A login-based CLI (a ChatGPT or Google account) talks to
	// another endpoint the gateway cannot take over: refuse, never run around it.
	if o.Kind != "claude" && AgentEnv(h, o.Name, o.Kind, o.Model)["OPENAI_API_KEY"] == "" {
		return fmt.Errorf("%w: %s needs the AI gateway, which only takes over an OpenAI-compatible API used with an API key (OPENAI_API_KEY in the office's variables or provider keys): a login-based %s session would bypass it", policy.ErrRefused, o.Name, o.Kind)
	}
	return nil
}

// GatewayNeeded: agent's level requires the AI gateway and its model is
// neither on this machine (a loopback endpoint sends nothing out) nor an
// on-prem endpoint its level exempts (provider gateway_exempt).
func GatewayNeeded(h *hive.Hive, o HireOpts, ep policy.Endpoint) bool {
	p, lv, req := policy.GatewayLevel(h, o.Name)
	if !req || ep.Kind == "local" {
		return false
	}
	_, ex := p.GatewayExempt(lv, o.Kind, o.Model, ep)
	return !ex
}

func init() {
	policy.StampFile = vaultPath
	// The vault's own values: the gateway and the mail redactor never let
	// them out (policy.SecretValues).
	policy.SecretValues = func(h *hive.Hive) []string {
		var out []string
		for _, s := range LoadSecrets(h) {
			if v := SecretValue(h, s.Name); v != "" {
				out = append(out, v)
			}
		}
		return out
	}
}
