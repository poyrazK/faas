from typing import Literal

AIDevelopmentIssueEnvironment = Literal["development", "preview", "production"]

AI_DEVELOPMENT_ISSUE_ENVIRONMENT_VALUES: set[AIDevelopmentIssueEnvironment] = {
    "development",
    "preview",
    "production",
}


def check_ai_development_issue_environment(value: str) -> AIDevelopmentIssueEnvironment:
    if value in AI_DEVELOPMENT_ISSUE_ENVIRONMENT_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AI_DEVELOPMENT_ISSUE_ENVIRONMENT_VALUES!r}")
