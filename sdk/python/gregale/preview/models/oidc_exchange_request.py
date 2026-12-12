from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.oidc_exchange_request_capability import (
    OIDCExchangeRequestCapability,
    check_oidc_exchange_request_capability,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.git_hub_ci_run_input import GitHubCIRunInput
    from ..models.git_hub_production_smoke_report import GitHubProductionSmokeReport
    from ..models.preview_browser_check_request import PreviewBrowserCheckRequest
    from ..models.staged_deployment_check_request import StagedDeploymentCheckRequest


T = TypeVar("T", bound="OIDCExchangeRequest")


@_attrs_define
class OIDCExchangeRequest:
    """Body for `POST /v1/auth/oidc/exchange`."""

    provider: str
    """IdP identifier (`github`, `gitlab`, `circleci`, or generic `oidc`). Used for audit attribution only — the
    issuer is pinned in the JWT `iss` claim."""
    token: str
    """Raw IdP-issued JWT (the IdP token from `ACTIONS_ID_TOKEN_REQUEST_TOKEN` etc.)."""
    aud: str
    """The `aud` claim the customer pinned in the action. Must match the trust policy's `audience` array verbatim."""
    github_ci: GitHubCIRunInput | Unset = UNSET
    """GitHub Actions run coordinates bound to the OIDC exchange."""
    app: str | Unset = UNSET
    """Optional app slug for audit attribution. Empty skips the audit app attribution."""
    capability: OIDCExchangeRequestCapability | Unset = UNSET
    """Optional closed OIDC capability profile. Omitting it requests a deploy bearer. `agent` exchanges a GitHub
    Actions token for an hour's `fp_run_` token acting as the agent connection named by `connection`."""
    connection: UUID | Unset = UNSET
    """The agent connection (its API key id) the `agent` capability exchanges for. Only with capability `agent`."""
    scopes: list[str] | Unset = UNSET
    """Narrows the `agent` run token to these of the connection's scopes. Each must be one the connection has; the
    token always keeps `agent` and `apps:read`. Omit to keep all of the connection's scopes. Only with capability
    `agent`."""
    browser_check: PreviewBrowserCheckRequest | Unset = UNSET
    """Select a PR preview or staged production release from its GitHub deployment status. Omit outcome to start
    the check."""
    production_smoke: GitHubProductionSmokeReport | Unset = UNSET
    """GitHub job and response evidence reported for an exact production smoke attempt."""
    deployment_check: StagedDeploymentCheckRequest | Unset = UNSET
    """Select an exact staged check for a GitHub Actions access exchange."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        provider = self.provider

        token = self.token

        aud = self.aud

        github_ci: dict[str, Any] | Unset = UNSET
        if not isinstance(self.github_ci, Unset):
            github_ci = self.github_ci.to_dict()

        app = self.app

        capability: str | Unset = UNSET
        if not isinstance(self.capability, Unset):
            capability = self.capability

        connection: str | Unset = UNSET
        if not isinstance(self.connection, Unset):
            connection = str(self.connection)

        scopes: list[str] | Unset = UNSET
        if not isinstance(self.scopes, Unset):
            scopes = self.scopes

        browser_check: dict[str, Any] | Unset = UNSET
        if not isinstance(self.browser_check, Unset):
            browser_check = self.browser_check.to_dict()

        production_smoke: dict[str, Any] | Unset = UNSET
        if not isinstance(self.production_smoke, Unset):
            production_smoke = self.production_smoke.to_dict()

        deployment_check: dict[str, Any] | Unset = UNSET
        if not isinstance(self.deployment_check, Unset):
            deployment_check = self.deployment_check.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "provider": provider,
                "token": token,
                "aud": aud,
            }
        )
        if github_ci is not UNSET:
            field_dict["github_ci"] = github_ci
        if app is not UNSET:
            field_dict["app"] = app
        if capability is not UNSET:
            field_dict["capability"] = capability
        if connection is not UNSET:
            field_dict["connection"] = connection
        if scopes is not UNSET:
            field_dict["scopes"] = scopes
        if browser_check is not UNSET:
            field_dict["browser_check"] = browser_check
        if production_smoke is not UNSET:
            field_dict["production_smoke"] = production_smoke
        if deployment_check is not UNSET:
            field_dict["deployment_check"] = deployment_check

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.git_hub_ci_run_input import GitHubCIRunInput
        from ..models.git_hub_production_smoke_report import GitHubProductionSmokeReport
        from ..models.preview_browser_check_request import PreviewBrowserCheckRequest
        from ..models.staged_deployment_check_request import StagedDeploymentCheckRequest

        d = dict(src_dict)
        provider = d.pop("provider")

        token = d.pop("token")

        aud = d.pop("aud")

        _github_ci = d.pop("github_ci", UNSET)
        github_ci: GitHubCIRunInput | Unset
        if isinstance(_github_ci, Unset):
            github_ci = UNSET
        else:
            github_ci = GitHubCIRunInput.from_dict(_github_ci)

        app = d.pop("app", UNSET)

        _capability = d.pop("capability", UNSET)
        capability: OIDCExchangeRequestCapability | Unset
        if isinstance(_capability, Unset):
            capability = UNSET
        else:
            capability = check_oidc_exchange_request_capability(_capability)

        _connection = d.pop("connection", UNSET)
        connection: UUID | Unset
        if isinstance(_connection, Unset):
            connection = UNSET
        else:
            connection = UUID(_connection)

        scopes = cast(list[str], d.pop("scopes", UNSET))

        _browser_check = d.pop("browser_check", UNSET)
        browser_check: PreviewBrowserCheckRequest | Unset
        if isinstance(_browser_check, Unset):
            browser_check = UNSET
        else:
            browser_check = PreviewBrowserCheckRequest.from_dict(_browser_check)

        _production_smoke = d.pop("production_smoke", UNSET)
        production_smoke: GitHubProductionSmokeReport | Unset
        if isinstance(_production_smoke, Unset):
            production_smoke = UNSET
        else:
            production_smoke = GitHubProductionSmokeReport.from_dict(_production_smoke)

        _deployment_check = d.pop("deployment_check", UNSET)
        deployment_check: StagedDeploymentCheckRequest | Unset
        if isinstance(_deployment_check, Unset):
            deployment_check = UNSET
        else:
            deployment_check = StagedDeploymentCheckRequest.from_dict(_deployment_check)

        oidc_exchange_request = cls(
            provider=provider,
            token=token,
            aud=aud,
            github_ci=github_ci,
            app=app,
            capability=capability,
            connection=connection,
            scopes=scopes,
            browser_check=browser_check,
            production_smoke=production_smoke,
            deployment_check=deployment_check,
        )

        oidc_exchange_request.additional_properties = d
        return oidc_exchange_request

    @property
    def additional_keys(self) -> list[str]:
        return list(self.additional_properties.keys())

    def __getitem__(self, key: str) -> Any:
        return self.additional_properties[key]

    def __setitem__(self, key: str, value: Any) -> None:
        self.additional_properties[key] = value

    def __delitem__(self, key: str) -> None:
        del self.additional_properties[key]

    def __contains__(self, key: str) -> bool:
        return key in self.additional_properties
