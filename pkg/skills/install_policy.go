package skills

import (
	"context"
	"fmt"
)

// InstallPolicy says which warnings a person has accepted for one install. The zero
// value accepts none, which is right wherever nobody can be asked, such as in an
// agent tool.
type InstallPolicy struct {
	AllowSuspicious bool
	AllowUnverified bool
}

type installPolicyKey struct{}

// WithInstallPolicy carries the policy to the registry that does the install.
func WithInstallPolicy(ctx context.Context, policy InstallPolicy) context.Context {
	return context.WithValue(ctx, installPolicyKey{}, policy)
}

func installPolicyFrom(ctx context.Context) InstallPolicy {
	policy, _ := ctx.Value(installPolicyKey{}).(InstallPolicy)
	return policy
}

// InstallBlockReason tells why a skill was refused before it was downloaded.
type InstallBlockReason string

const (
	InstallBlockedMalware    InstallBlockReason = "malware"
	InstallBlockedSuspicious InstallBlockReason = "suspicious"
	// InstallBlockedUnverified means that the registry did not answer the question
	// whether the skill is safe.
	InstallBlockedUnverified InstallBlockReason = "unverified"
)

// InstallBlockedError is returned before anything is downloaded.
type InstallBlockedError struct {
	Slug    string
	Reason  InstallBlockReason
	Summary string
	Err     error
}

func (e *InstallBlockedError) Error() string {
	switch e.Reason {
	case InstallBlockedMalware:
		return fmt.Sprintf("skill %q is flagged as malicious and cannot be installed", e.Slug)
	case InstallBlockedSuspicious:
		return fmt.Sprintf("skill %q is flagged as suspicious and needs the approval of a person", e.Slug)
	default:
		return fmt.Sprintf("the malware check for skill %q could not be done and a person has to approve it", e.Slug)
	}
}

func (e *InstallBlockedError) Unwrap() error { return e.Err }

// checkInstallAllowed applies the policy to what the registry says about a skill.
// metaErr is the reason why there is no information.
func checkInstallAllowed(ctx context.Context, slug string, meta *SkillMeta, metaErr error) error {
	policy := installPolicyFrom(ctx)
	blocked := &InstallBlockedError{Slug: slug, Err: metaErr}
	switch {
	case meta == nil:
		if policy.AllowUnverified {
			return nil
		}
		blocked.Reason = InstallBlockedUnverified
	case meta.IsMalwareBlocked:
		blocked.Reason = InstallBlockedMalware
	case meta.IsSuspicious && !policy.AllowSuspicious:
		blocked.Reason = InstallBlockedSuspicious
		blocked.Summary = meta.Summary
	default:
		return nil
	}
	return blocked
}
