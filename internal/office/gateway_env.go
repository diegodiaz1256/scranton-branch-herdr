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

// EndpointOf is where an agent's model API is: a local model server, a base
// URL set for it in the office's variables, or the engine's own API.
func EndpointOf(h *hive.Hive, o HireOpts) policy.Endpoint {
	if s, _, ok := localModel(o.Model); ok {
		return policy.Classify(s.Base)
	}
	if v := BaseURLVar(o.Kind); v != "" {
		if u := AgentEnv(h, o.Name, o.Kind, o.Model)[v]; u != "" {
			return policy.Classify(u)
		}
	}
	return policy.Endpoint{Kind: "default"}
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
	if !GatewayNeeded(h, o.Name, ep) {
		return nil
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
// not on this machine (a loopback endpoint sends nothing out).
func GatewayNeeded(h *hive.Hive, agent string, ep policy.Endpoint) bool {
	_, _, req := policy.GatewayLevel(h, agent)
	return req && ep.Kind != "local"
}

func init() {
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
