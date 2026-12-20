package main

import (
	"fmt"
	"io"
	"os"

	"github.com/wgzhao/mongo-go/internal/config"
)

func handleProfileActions(opts *config.Options) (bool, int) {
	return handleProfileActionsTo(opts, os.Stdout, os.Stderr)
}

func handleProfileActionsTo(opts *config.Options, stdout, stderr io.Writer) (bool, int) {
	if !opts.ListProfiles && opts.SaveProfile == "" && opts.DeleteProfile == "" {
		return false, 0
	}

	cfgPath, err := config.ResolveProfilePath(opts.ConfigFile)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
		return true, 1
	}

	if opts.ListProfiles {
		store, err := config.LoadProfileStore(cfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 1
		}
		names := store.Names()
		if len(names) == 0 {
			fmt.Fprintf(stdout, "No saved profiles in %s\n", cfgPath)
			return true, 0
		}
		maxLen := 0
		for _, n := range names {
			if len(n) > maxLen {
				maxLen = len(n)
			}
		}
		for _, n := range names {
			fmt.Fprintf(stdout, "%-*s  %s\n", maxLen, n, store.Profiles[n].RedactedSummary())
		}
		return true, 0
	}

	if opts.SaveProfile != "" {
		if err := config.ValidateProfileName(opts.SaveProfile); err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 2
		}
		store, err := config.LoadProfileStore(cfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 1
		}
		p := config.ProfileFromOptions(opts)
		store.Profiles[opts.SaveProfile] = p
		if err := config.SaveProfileStore(cfgPath, store); err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 1
		}
		fmt.Fprintf(stdout, "Saved profile %q (%s) to %s\n", opts.SaveProfile, p.RedactedSummary(), cfgPath)
		if opts.HasPasswordToStrip() {
			fmt.Fprintln(stderr, "Warning: password was not saved to profile; set the MONGO_GO_PASSWORD environment variable or pass -p when connecting.")
		}
		return true, 0
	}

	if opts.DeleteProfile != "" {
		store, err := config.LoadProfileStore(cfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 1
		}
		if _, ok := store.Profiles[opts.DeleteProfile]; !ok {
			fmt.Fprintf(stderr, "Error: profile %q not found in %s\n", opts.DeleteProfile, cfgPath)
			return true, 1
		}
		delete(store.Profiles, opts.DeleteProfile)
		if err := config.SaveProfileStore(cfgPath, store); err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 1
		}
		fmt.Fprintf(stdout, "Deleted profile %q from %s\n", opts.DeleteProfile, cfgPath)
		return true, 0
	}

	return false, 0
}
