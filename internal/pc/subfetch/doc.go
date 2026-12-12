// Package subfetch downloads a subscription (a server list from a provider)
// over HTTPS from the physical uplink, with fixed size, time, redirect and
// address limits, and reads its metadata. It never returns or logs the URL.
//
// Network access goes through the Dialer and Resolver that the parent wires;
// the system resolver and environment proxy settings are never used.
package subfetch
