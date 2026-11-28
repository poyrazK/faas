/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * `true` lets this write change the key's kind: a sealed key becomes
 * plain (or the reverse) and the other kind's row is removed. Omitted,
 * a key held as the other kind answers 409 `env_key_kind_conflict`
 * (ADR-20261128195037).
 *
 */
export type ReplaceKindQuery = boolean;
