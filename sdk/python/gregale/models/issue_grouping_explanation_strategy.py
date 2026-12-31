from typing import Literal

IssueGroupingExplanationStrategy = Literal[
    "browser-v1", "cause-chain-v1", "failure-site-v1", "http-status-v1", "legacy", "runtime-v1"
]

ISSUE_GROUPING_EXPLANATION_STRATEGY_VALUES: set[IssueGroupingExplanationStrategy] = {
    "browser-v1",
    "cause-chain-v1",
    "failure-site-v1",
    "http-status-v1",
    "legacy",
    "runtime-v1",
}


def check_issue_grouping_explanation_strategy(value: str) -> IssueGroupingExplanationStrategy:
    if value in ISSUE_GROUPING_EXPLANATION_STRATEGY_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ISSUE_GROUPING_EXPLANATION_STRATEGY_VALUES!r}")
