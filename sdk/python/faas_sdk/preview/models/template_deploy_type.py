from typing import Literal

TemplateDeployType = Literal["app", "function"]

TEMPLATE_DEPLOY_TYPE_VALUES: set[TemplateDeployType] = {
    "app",
    "function",
}


def check_template_deploy_type(value: str) -> TemplateDeployType:
    if value in TEMPLATE_DEPLOY_TYPE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {TEMPLATE_DEPLOY_TYPE_VALUES!r}")
