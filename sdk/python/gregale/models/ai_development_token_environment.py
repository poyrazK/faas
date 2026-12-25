from typing import Literal

AIDevelopmentTokenEnvironment = Literal["development", "preview", "production"]

AI_DEVELOPMENT_TOKEN_ENVIRONMENT_VALUES: set[AIDevelopmentTokenEnvironment] = {
    "development",
    "preview",
    "production",
}


def check_ai_development_token_environment(value: str) -> AIDevelopmentTokenEnvironment:
    if value in AI_DEVELOPMENT_TOKEN_ENVIRONMENT_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AI_DEVELOPMENT_TOKEN_ENVIRONMENT_VALUES!r}")
