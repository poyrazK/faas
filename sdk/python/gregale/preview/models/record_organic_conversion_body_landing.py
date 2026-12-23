from typing import Literal

RecordOrganicConversionBodyLanding = Literal[
    "articles",
    "cloud_run_timeout",
    "compatibility",
    "discord_hosting",
    "docker_hosting",
    "docs",
    "features",
    "free_backend",
    "go_deadline",
    "home",
    "integration_chatgpt",
    "integration_claude_code",
    "mcp_comparison",
    "mcp_hosting",
    "postgres_docs",
    "postgres_pricing",
    "pricing",
    "railway_alternatives",
    "railway_comparison",
    "railway_migration",
    "realtime_hosting",
    "research",
    "scale_to_zero",
    "solutions",
    "templates",
    "tools",
    "vs",
    "websocket_comparison",
]

RECORD_ORGANIC_CONVERSION_BODY_LANDING_VALUES: set[RecordOrganicConversionBodyLanding] = {
    "articles",
    "cloud_run_timeout",
    "compatibility",
    "discord_hosting",
    "docker_hosting",
    "docs",
    "features",
    "free_backend",
    "go_deadline",
    "home",
    "integration_chatgpt",
    "integration_claude_code",
    "mcp_comparison",
    "mcp_hosting",
    "postgres_docs",
    "postgres_pricing",
    "pricing",
    "railway_alternatives",
    "railway_comparison",
    "railway_migration",
    "realtime_hosting",
    "research",
    "scale_to_zero",
    "solutions",
    "templates",
    "tools",
    "vs",
    "websocket_comparison",
}


def check_record_organic_conversion_body_landing(value: str) -> RecordOrganicConversionBodyLanding:
    if value in RECORD_ORGANIC_CONVERSION_BODY_LANDING_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RECORD_ORGANIC_CONVERSION_BODY_LANDING_VALUES!r}")
