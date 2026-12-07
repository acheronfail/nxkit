# Open-DBI source

The installer, content parsers, NCZ decoder, and HTTP range reader come from
the Unlicense Open-DBI reconstruction and the adapted checkout provided for
NXKit. The upstream baseline was mrbeige1/open-dbi at
`841d38a8dc8499c2cca2c0ac8564a1b3402a2717`. See [LICENSE](LICENSE).

NXKit uses the keyless Horizon content-metadata path. The HTTP client was adapted
for NXKit pairing, status, and cancellation. The companion supplies its own
diagnostics sink and user interface.

The NXKit USB bulk device setup also uses the Open-DBI usb:ds transport as a
reference. Session framing and desktop communication are NXKit code.
