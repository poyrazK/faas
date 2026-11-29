// The journey checks that a Nuxt app over its plan's app layer cap ships only
// its Nitro output (ADR-20261129100000).
export default defineNuxtConfig({
  compatibilityDate: "2025-07-15",
  telemetry: false,
});
