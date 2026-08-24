//go:build ts_omit_useproxy

package tailnet

import "tailscale.com/net/netutil"

// Referencing the patch sentinel makes a tag-only build fail at compile time;
// the supported native binary must use the repository build wrapper as well.
const nativeProxySupportOmitted = netutil.CodexRemoteDirectTransport
