package addons

import (
	"fmt"
	"strings"
)

// A gateway lets the sandbox use a web repository that needs a login (an
// artifact repository) without the login being in the sandbox. It is declared in
// addon.json, naming three of the add-on's settings:
//
//	"gateway": {"url": "mirror-url", "user": "mirror-user", "password": "mirror-password"}
//
// While the owner has saved a user or a password, the sandbox is told the address
// of the gateway, http://unire-artifacts/<id>/, wherever it uses ${mirror-url}.
// Sandbox traffic to that name goes through Unire's network proxy, which hands it
// to Unire; Unire fetches the same path below the real address with the login
// added and returns the answer. Only GET and HEAD are served. The login is read
// when a request comes, so changing it applies at once.

// GatewayHost is the virtual host name the sandbox calls.
const GatewayHost = "unire-artifacts"

// GatewaySpec names the settings that make up a gateway.
type GatewaySpec struct {
	URL      string `json:"url"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
}

// GatewayURL is where the sandbox reaches the gateway of the add-on id.
func GatewayURL(id string) string { return "http://" + GatewayHost + "/" + id + "/" }

func validateGateway(g *GatewaySpec, byKey map[string]Setting) error {
	if g == nil {
		return nil
	}
	check := func(key, what string, types ...string) error {
		if key == "" {
			return nil
		}
		st, ok := byKey[key]
		if !ok {
			return fmt.Errorf("gateway: %s %q is not a setting", what, key)
		}
		for _, t := range types {
			if st.Type == t {
				return nil
			}
		}
		return fmt.Errorf("gateway: %s %q must be a %s setting", what, key, strings.Join(types, " or "))
	}
	if g.URL == "" {
		return fmt.Errorf("gateway needs a url setting")
	}
	if err := check(g.URL, "url", TypeURL); err != nil {
		return err
	}
	if g.User == "" && g.Password == "" {
		return fmt.Errorf("gateway needs a user or a password setting")
	}
	if err := check(g.User, "user", TypeText); err != nil {
		return err
	}
	return check(g.Password, "password", TypeSecret)
}

// GatewayInUse reports whether the owner saved a login, so that the sandbox
// should use the gateway; value gives the setting values (a secret as itself).
func (a Addon) GatewayInUse(value func(key string) string) bool {
	g := a.Gateway
	if g == nil || value(g.URL) == "" {
		return false
	}
	return (g.User != "" && value(g.User) != "") || (g.Password != "" && value(g.Password) != "")
}
