KnurlOS contains the work of other people. Thank you.
{{ range . }}
==============================================================================
{{ .Name }} {{ .Version }} ({{ .LicenseName }})
==============================================================================

{{ .LicenseText }}
{{ end }}