package sandbox

import (
	"path/filepath"
	"strings"

	"github.com/chenys101/pieqi/sandboxd/trust"
)

// setupUninstallBoundaries documents what `pieqi sandbox setup --uninstall`
// deliberately does NOT delete. Those artifacts belong to the srt-win installer
// or manual operator cleanup.
func setupUninstallBoundaries() []string {
	return []string{
		"srt-win.exe executable is not deleted (owned by the srt-win installer or manual removal)",
		"sandbox account and system-level srt-win installation (WFP/profile/HKLM\\SOFTWARE\\sandbox-runtime) are not deleted (owned by the srt-win installer or manual removal)",
		"persistent grants not attributable to pieqi are preserved and reported as residual",
	}
}

// runSetupUninstall implements the ordered, idempotent, fail-closed uninstall
// flow:
//
//  1. elevation check (zero side effects when not elevated);
//  2. read current registry contract + resolver state (never executes srt-win);
//  3. verify the candidate srt-win executable; only when trusted query
//     `srt-win status` and forget pieqi-owned persistent grant roots;
//     when untrusted, skip grant cleanup, keep the explicit unverified reason
//     and still remove the registry contract;
//  4. delete HKLM\SOFTWARE\pieqi\srt (absent = already clean, idempotent);
//  5. report structured cleanup/residual/boundary state.
func runSetupUninstall(res SetupResult, opts SetupOptions, deps SetupDeps) SetupResult {
	_ = opts
	res.Boundaries = setupUninstallBoundaries()

	// (a) Elevation check first: non-elevated runs must have zero side effects.
	if deps.Elevation == nil {
		return res.fail("elevation", SetupCodeElevationCheckFailed, "elevation checker is not configured")
	}
	elevated, err := deps.Elevation.IsElevated()
	if err != nil {
		return res.fail("elevation", SetupCodeElevationCheckFailed, "cannot determine process elevation")
	}
	if !elevated {
		return res.fail("elevation", SetupCodeElevationRequired,
			"administrator elevation is required; rerun pieqi sandbox setup --uninstall from an elevated terminal")
	}
	res.addStep("elevation", setupStepOK, "", "elevated administrator token")

	// (b) Read current contract + resolver state (read-only; never executes).
	if deps.Registry == nil {
		return res.fail("contract_read", SetupCodeRegistryReadFailed, "registry store is not configured")
	}
	contract, found, rerr := deps.Registry.Read()
	if rerr != nil {
		code := ResolverErrorCode(rerr)
		if code == "" {
			code = SetupCodeRegistryReadFailed
		}
		return res.fail("contract_read", code, "cannot read srt registry contract")
	}
	res.addStep("contract_read", setupStepOK, "", "current srt registry contract state read")
	if found {
		res.Registry = &SetupRegistryReport{
			Action:      "present",
			Schema:      contract.Schema,
			InstallPath: contract.InstallPath,
			Version:     strings.TrimSpace(contract.Version),
			ExeSHA256:   strings.ToLower(strings.TrimSpace(contract.ExeSHA256)),
			Complete:    contract.Complete,
		}
	}

	var resolved ResolvedSrtWin
	resolverOK := false
	if deps.Resolver != nil {
		r, rerr := deps.Resolver.Resolve()
		if rerr == nil {
			resolved = r
			resolverOK = true
			res.ResolverSource = string(r.Source)
			res.Version = strings.TrimSpace(r.Version)
			res.ExeSHA256 = strings.ToLower(strings.TrimSpace(r.SHA256))
		} else if code := ResolverErrorCode(rerr); code != "" {
			res.addWarning("resolver state could not be verified (" + code + ")")
		}
	}

	// Determine trust without executing srt-win.
	candidate := ""
	if resolverOK && strings.TrimSpace(resolved.Path) != "" {
		candidate = strings.TrimSpace(resolved.Path)
	} else if found {
		if cleanInstall, perr := trust.ValidateTrustPath(contract.InstallPath); perr == nil && !isVolumeRootPath(cleanInstall) {
			candidate = filepath.Join(cleanInstall, trust.SrtExecutableName)
		}
	}
	trusted := false
	if candidate != "" && deps.TrustVerifier != nil {
		if _, terr := deps.TrustVerifier.Verify(candidate); terr == nil {
			trusted = true
		} else if code := TrustErrorCode(terr); code != "" {
			res.addWarning("srt-win trust verification failed (" + code + ")")
		}
	}

	// (c) Persistent grant cleanup before registry deletion.
	grants := &SetupGrantReport{}
	res.Grants = grants
	if !trusted {
		grants.Status = "skipped_unverified"
		grants.ReasonCode = SetupCodeSrtWinUnverified
		grants.Note = "srt-win is unverified; persistent grant cleanup and account cleanup were not executed"
		res.addReasonCode(SetupCodeSrtWinUnverified)
		res.addWarning("srt-win is unverified; persistent grant cleanup and account cleanup were not executed (registry contract removal still performed)")
		res.addStep("grant_cleanup", setupStepSkipped, SetupCodeSrtWinUnverified,
			"srt-win executable is not verified/trusted; srt-win was not executed")
	} else if deps.Grants == nil {
		return res.fail("grant_cleanup", SetupCodeGrantCleanerUnavailable, "persistent grant cleaner is not configured")
	} else {
		status, gerr := deps.Grants.ListPersistentGrants(candidate)
		if gerr != nil {
			return res.fail("grant_cleanup", SetupCodeGrantQueryFailed, "cannot query srt-win persistent grants")
		}
		grants.State = status.State
		grants.Found = append([]string(nil), status.Roots...)
		cleaned := make([]string, 0, len(status.Roots))
		residual := make([]SetupGrantResidual, 0)
		failed := false
		for _, root := range status.Roots {
			owned, known := false, false
			if deps.GrantOwnership != nil {
				owned, known = deps.GrantOwnership.Owns(root)
			}
			if !known {
				residual = append(residual, SetupGrantResidual{Path: root, Reason: "ownership_unknown"})
				continue
			}
			if !owned {
				residual = append(residual, SetupGrantResidual{Path: root, Reason: "not_pieqi_owned"})
				continue
			}
			fres, ferr := deps.Grants.ForgetPersistentGrant(candidate, root)
			if ferr != nil {
				failed = true
				residual = append(residual, SetupGrantResidual{Path: root, Reason: "forget_failed"})
				continue
			}
			st := strings.ToLower(strings.TrimSpace(fres.Status))
			if st != "removed" && st != "absent" {
				failed = true
				residual = append(residual, SetupGrantResidual{Path: root, Reason: "forget_failed"})
				continue
			}
			cleaned = append(cleaned, root)
		}
		for _, pending := range status.Pending {
			residual = append(residual, SetupGrantResidual{Path: pending, Reason: "pending"})
		}
		grants.Cleaned = cleaned
		grants.Residual = residual
		if failed {
			grants.Status = "failed"
			grants.ReasonCode = SetupCodeGrantForgetFailed
			return res.fail("grant_cleanup", SetupCodeGrantForgetFailed,
				"failed to forget pieqi persistent grant root(s); registry contract was not removed")
		}
		if len(residual) > 0 {
			grants.Status = "residual"
			grants.ReasonCode = SetupCodeGrantResidual
			res.addReasonCode(SetupCodeGrantResidual)
			res.addWarning("persistent grant roots not attributable to pieqi (or pending) were preserved as residual; clean them manually only after verifying ownership")
			res.addStep("grant_cleanup", setupStepOK, SetupCodeGrantResidual,
				"pieqi persistent grants cleaned; residual grants preserved")
		} else {
			grants.Status = "cleaned"
			res.addStep("grant_cleanup", setupStepOK, "", "pieqi persistent grants cleaned")
		}
	}

	// (d) Delete HKLM\SOFTWARE\pieqi\srt (absent = already cleaned, idempotent).
	if !found {
		if res.Registry == nil {
			res.Registry = &SetupRegistryReport{}
		}
		res.Registry.Action = "absent"
		res.Registry.Complete = 0
		res.addStep("registry_remove", setupStepOK, "", "srt registry contract key is already absent")
	} else {
		if err := deps.Registry.DeleteKey(); err != nil {
			return res.fail("registry_remove", SetupCodeRegistryDeleteFailed,
				"failed to delete srt registry contract key")
		}
		_, stillFound, verr := deps.Registry.Read()
		if verr != nil {
			return res.fail("registry_remove", SetupCodeRegistryDeleteVerifyFailed,
				"cannot verify srt registry contract removal")
		}
		if stillFound {
			return res.fail("registry_remove", SetupCodeRegistryDeleteVerifyFailed,
				"srt registry contract key is still present after delete")
		}
		res.Registry.Action = "deleted"
		res.Registry.Complete = 0
		res.addStep("registry_remove", setupStepOK, "", "srt registry contract key deleted (64-bit view)")
	}

	res.OK = true
	return res
}
