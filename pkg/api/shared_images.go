package api

// adr: 20261225133000

import "time"

const (
	// SharedImageFormat names what imaged puts in a shared image copy beyond
	// the image itself (guest-init, the app manifest, the passwd table). Raise
	// it when a copy built by an older imaged must not be reused.
	SharedImageFormat = 1
	// SharedImageIdleRetention is how long a shared copy nothing names any
	// more is kept after it was last used or prepared.
	SharedImageIdleRetention = 7 * 24 * time.Hour
	// SharedImageBuildTTL is how long an unpublished copy counts as still
	// being built; after it the copy is an abandoned build.
	SharedImageBuildTTL = 24 * time.Hour
	// PopularSandboxImageCheck is how often one node looks for popular images
	// to prepare. The check costs one manifest HEAD per image, which Docker
	// Hub does not count as a pull.
	PopularSandboxImageCheck = time.Hour
	// PopularSandboxImageRetry is how long a popular image that could not be
	// prepared is left alone.
	PopularSandboxImageRetry = 24 * time.Hour
)

// PopularSandboxImage is a public image imaged prepares before any account
// asks for it.
type PopularSandboxImage struct {
	// Ref is the public reference, as a customer writes it.
	Ref string
	// MinPlan is the smallest plan whose image size limit the image fits.
	MinPlan Plan
}

// PopularSandboxImages is the curated list (ADR-20261225133000 §5). It is
// platform code, never customer input. An image is prepared once per plan
// from MinPlan up, because the plan sets the size of its filesystem.
var PopularSandboxImages = []PopularSandboxImage{
	{Ref: "ubuntu:24.04", MinPlan: PlanHobby},
	{Ref: "python:3.12-slim", MinPlan: PlanHobby},
	{Ref: "node:22", MinPlan: PlanScale},
	{Ref: "node:22-slim", MinPlan: PlanHobby},
	{Ref: "python:3.12", MinPlan: PlanScale},
	{Ref: "python:3.13-slim", MinPlan: PlanHobby},
	{Ref: "node:24", MinPlan: PlanScale},
	{Ref: "node:24-slim", MinPlan: PlanHobby},
	{Ref: "node:22-alpine", MinPlan: PlanHobby},
	{Ref: "debian:bookworm-slim", MinPlan: PlanHobby},
	{Ref: "alpine:latest", MinPlan: PlanHobby},
}

// SharedImagePlans are the plans that can run a registry image in a sandbox
// or an image run, smallest first.
func SharedImagePlans() []Plan {
	var out []Plan
	for _, p := range []Plan{PlanFree, PlanHobby, PlanPro, PlanScale} {
		if p.JobsAllowed() {
			out = append(out, p)
		}
	}
	return out
}

// Plans are the plans i is prepared for.
func (i PopularSandboxImage) Plans() []Plan {
	var out []Plan
	for _, p := range SharedImagePlans() {
		if p.PlanIndex() >= i.MinPlan.PlanIndex() {
			out = append(out, p)
		}
	}
	return out
}
