package version

// Version is the Windows client/service/MSI product version.
const Version = "2.3.0"

func Label() string {
	return "v" + Version
}
