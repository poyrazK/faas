import { parseDuration, type Duration } from './workflows.js';
import type { ModelUsage } from './workflow-agents.js';

export interface AgentBudget {
  maxTurns?: number;
  /** Reservations include valid requests awaiting or denied approval. */
  maxToolCalls?: number;
  maxSandboxJobs?: number;
  maxDuration?: Duration;
  maxTokens?: number;
  /** Stop after a reported turn reaches this estimate. Requires explicit pricing. */
  maxCostUSD?: number;
  pricing?: { inputUSDPerMillionTokens: number; outputUSDPerMillionTokens: number };
}

export interface AgentBudgetReport {
  stopReason: string;
  limits: Omit<AgentBudget, 'maxDuration'> & { maxTurns: number; maxDurationMs?: number };
  used: {
    turns: number;
    toolCalls: number;
    sandboxJobs: number;
    elapsedMs: number;
    tokens?: number;
    estimatedCostUSD?: number;
  };
}

export function budgetLimits(budget: AgentBudget, legacyTurns: number | undefined, defaultTurns: number): AgentBudgetReport['limits'] {
  const { maxDuration, maxTurns = legacyTurns ?? defaultTurns, pricing, maxCostUSD, ...limits } = budget;
  if (legacyTurns !== undefined && legacyTurns !== maxTurns) throw new Error('conflicting maxTurns limits');
  if (!Number.isInteger(maxTurns) || maxTurns < 1 || maxTurns > 200) throw new Error('maxTurns must be between 1 and 200');
  for (const key of ['maxToolCalls', 'maxSandboxJobs', 'maxTokens'] as const) {
    const limit = limits[key];
    if (limit !== undefined && (!Number.isSafeInteger(limit) || limit < (key === 'maxTokens' ? 1 : 0))) {
      throw new Error('invalid ' + key);
    }
  }
  const maxDurationMs = maxDuration === undefined ? undefined : parseDuration(maxDuration);
  if (maxDurationMs !== undefined && (!Number.isSafeInteger(maxDurationMs) || maxDurationMs < 1)) throw new Error('invalid maxDuration');
  if (maxCostUSD !== undefined && (!Number.isFinite(maxCostUSD) || maxCostUSD <= 0 || !pricing)) {
    throw new Error('maxCostUSD needs a positive limit and explicit pricing');
  }
  if (pricing && ![pricing.inputUSDPerMillionTokens, pricing.outputUSDPerMillionTokens].every(price => Number.isFinite(price) && price >= 0)) {
    throw new Error('invalid token pricing');
  }
  // Persist only declared fields, even for untyped JavaScript callers.
  return {
    maxTurns, maxDurationMs, maxCostUSD, maxToolCalls: limits.maxToolCalls,
    maxSandboxJobs: limits.maxSandboxJobs, maxTokens: limits.maxTokens,
    pricing: pricing && {
      inputUSDPerMillionTokens: pricing.inputUSDPerMillionTokens,
      outputUSDPerMillionTokens: pricing.outputUSDPerMillionTokens,
    },
  };
}

export function modelSpend(usage: ModelUsage, complete: boolean, limits: AgentBudgetReport['limits']) {
  const { pricing, maxCostUSD, maxTokens } = limits;
  if (!complete) {
    return { reason: maxCostUSD !== undefined || maxTokens !== undefined ? 'usage_unavailable' : undefined };
  }
  const tokens = usage.inputTokens + usage.outputTokens;
  const estimatedCostUSD = pricing && (
    usage.inputTokens * pricing.inputUSDPerMillionTokens + usage.outputTokens * pricing.outputUSDPerMillionTokens
  ) / 1_000_000;
  const reason = maxTokens !== undefined && tokens >= maxTokens ? 'max_tokens'
    : maxCostUSD !== undefined && estimatedCostUSD !== undefined && estimatedCostUSD >= maxCostUSD ? 'max_cost_usd' : undefined;
  return { tokens, estimatedCostUSD, reason };
}
