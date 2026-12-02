package main

// dataAPISDKVersion is the published @gregale/data version this CLI installs
// when onboard or integrate gets neither --bundle nor --sdk-version
// (ADR-20261129120500). It must equal sdk/data/package.json's version;
// TestDataAPISDKVersionMatchesPackage keeps them in step.
const dataAPISDKVersion = "0.1.1"

// defaultDataAPISDKVersion fills in the npm SDK version when no source was
// chosen, so the published package is the default and bundles are opt-in.
func defaultDataAPISDKVersion(bundle string, version *string) {
	if bundle == "" && *version == "" {
		*version = dataAPISDKVersion
	}
}
