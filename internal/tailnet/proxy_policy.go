package tailnet

import (
	"errors"
	"fmt"
	"net/url"
	"sync"

	"tailscale.com/net/tshttpproxy"
)

var (
	installDirectProxyPolicyOnce sync.Once
	installDirectProxyPolicyErr  error
)

// installDirectProxyPolicy makes the native embedded node connect to the
// Tailscale control plane and DERP directly. The build tag also removes
// Tailscale's separate ALL_PROXY SOCKS wrapper; SetProxyFunc covers direct
// calls to tshttpproxy in this process.
func installDirectProxyPolicy() error {
	installDirectProxyPolicyOnce.Do(func() {
		if !nativeProxySupportOmitted {
			installDirectProxyPolicyErr = errors.New("native embedded tailnet requires the repository direct-connect build; run make build")
			return
		}
		if err := tshttpproxy.SetProxyFunc(func(*url.URL) (*url.URL, error) { return nil, nil }); err != nil {
			installDirectProxyPolicyErr = fmt.Errorf("install native tailnet direct-connect proxy policy before startup: %w", err)
		}
	})
	return installDirectProxyPolicyErr
}
