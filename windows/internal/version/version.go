package version

// Version is the Windows client/service/MSI product version.
const Version = "2.4.1"

func Label() string {
	return "v" + Version
}
