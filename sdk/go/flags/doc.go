// Package flags evaluates Gregale feature flags in an application: boolean and
// variant flags, targeting rules, staged rollouts, experiments and event
// tracking. NewGregaleFlags creates the client, Start loads the environment's
// flag configuration and keeps it fresh, and Middleware gives each request its
// customer so Boolean and Variant can decide.
//
// This is the stable import path (ADR-20261210122852 §3). Package preview
// keeps deprecated aliases of these names for one release cycle after flags
// reach beta.
package flags
