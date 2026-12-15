from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.account_response_plan import AccountResponsePlan, check_account_response_plan
from ..models.account_response_requested_plan import AccountResponseRequestedPlan, check_account_response_requested_plan
from ..models.account_response_status import AccountResponseStatus, check_account_response_status
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.account_abuse_hold import AccountAbuseHold
    from ..models.account_limits import AccountLimits
    from ..models.app_agent_binding import AppAgentBinding
    from ..models.key_org import KeyOrg


T = TypeVar("T", bound="AccountResponse")


@_attrs_define
class AccountResponse:
    """Account profile: id, email verification state, plan, status, limits snapshot, current-month usage, deployed-app
    count, and developer-environment count.

    """

    id: str
    email: str
    email_verified: bool
    plan: AccountResponsePlan
    status: AccountResponseStatus
    limits: AccountLimits
    """Plan-driven quota, resource caps, and trigger capabilities returned by GET /v1/account."""
    usage_gb_hours: float
    app_count: int
    developer_app_count: int
    """Live `gregale dev` environments; these do not consume deployed_apps slots."""
    created_at: datetime.datetime | Unset = UNSET
    """Account creation time in UTC. Omitted when unavailable."""
    display_name: str | Unset = UNSET
    """Optional display name; absent when unset."""
    email_verification_grace_ends_at: datetime.datetime | Unset = UNSET
    """30-day verification deadline; present only while email_verified is false."""
    github_install_id: None | str | Unset = UNSET
    plan_change_status: str | Unset = UNSET
    requested_plan: AccountResponseRequestedPlan | Unset = UNSET
    effective_at: datetime.datetime | Unset = UNSET
    business_name: str | Unset = UNSET
    """Legal business name used on future invoices."""
    billing_address: str | Unset = UNSET
    """Free-form billing address used on future invoices."""
    tax_id: str | Unset = UNSET
    """Customer tax/VAT identifier used on future invoices."""
    key_scopes: list[str] | Unset = UNSET
    """Scopes of the API key that authenticated this request; absent for a dashboard session. An agent key (scope
    agent) lists the tools the hosted MCP server offers it."""
    key_app: AppAgentBinding | Unset = UNSET
    """Immutable app binding of an app-scoped headless agent credential; absent for account keys."""
    key_org: KeyOrg | Unset = UNSET
    """The shared organization an API key acts in."""
    key_projects: list[str] | Unset = UNSET
    """Slugs of the projects the authenticating key is limited to; absent when the key reaches every project."""
    abuse_hold: AccountAbuseHold | Unset = UNSET
    """Present while the account is on an abuse hold: outbound traffic from its workloads matched a scanning or
    abuse pattern, so nothing runs or deploys until an operator releases it."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        email = self.email

        email_verified = self.email_verified

        plan: str = self.plan

        status: str = self.status

        limits = self.limits.to_dict()

        usage_gb_hours = self.usage_gb_hours

        app_count = self.app_count

        developer_app_count = self.developer_app_count

        created_at: str | Unset = UNSET
        if not isinstance(self.created_at, Unset):
            created_at = self.created_at.isoformat()

        display_name = self.display_name

        email_verification_grace_ends_at: str | Unset = UNSET
        if not isinstance(self.email_verification_grace_ends_at, Unset):
            email_verification_grace_ends_at = self.email_verification_grace_ends_at.isoformat()

        github_install_id: None | str | Unset
        if isinstance(self.github_install_id, Unset):
            github_install_id = UNSET
        else:
            github_install_id = self.github_install_id

        plan_change_status = self.plan_change_status

        requested_plan: str | Unset = UNSET
        if not isinstance(self.requested_plan, Unset):
            requested_plan = self.requested_plan

        effective_at: str | Unset = UNSET
        if not isinstance(self.effective_at, Unset):
            effective_at = self.effective_at.isoformat()

        business_name = self.business_name

        billing_address = self.billing_address

        tax_id = self.tax_id

        key_scopes: list[str] | Unset = UNSET
        if not isinstance(self.key_scopes, Unset):
            key_scopes = self.key_scopes

        key_app: dict[str, Any] | Unset = UNSET
        if not isinstance(self.key_app, Unset):
            key_app = self.key_app.to_dict()

        key_org: dict[str, Any] | Unset = UNSET
        if not isinstance(self.key_org, Unset):
            key_org = self.key_org.to_dict()

        key_projects: list[str] | Unset = UNSET
        if not isinstance(self.key_projects, Unset):
            key_projects = self.key_projects

        abuse_hold: dict[str, Any] | Unset = UNSET
        if not isinstance(self.abuse_hold, Unset):
            abuse_hold = self.abuse_hold.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "email": email,
                "email_verified": email_verified,
                "plan": plan,
                "status": status,
                "limits": limits,
                "usage_gb_hours": usage_gb_hours,
                "app_count": app_count,
                "developer_app_count": developer_app_count,
            }
        )
        if created_at is not UNSET:
            field_dict["created_at"] = created_at
        if display_name is not UNSET:
            field_dict["display_name"] = display_name
        if email_verification_grace_ends_at is not UNSET:
            field_dict["email_verification_grace_ends_at"] = email_verification_grace_ends_at
        if github_install_id is not UNSET:
            field_dict["github_install_id"] = github_install_id
        if plan_change_status is not UNSET:
            field_dict["plan_change_status"] = plan_change_status
        if requested_plan is not UNSET:
            field_dict["requested_plan"] = requested_plan
        if effective_at is not UNSET:
            field_dict["effective_at"] = effective_at
        if business_name is not UNSET:
            field_dict["business_name"] = business_name
        if billing_address is not UNSET:
            field_dict["billing_address"] = billing_address
        if tax_id is not UNSET:
            field_dict["tax_id"] = tax_id
        if key_scopes is not UNSET:
            field_dict["key_scopes"] = key_scopes
        if key_app is not UNSET:
            field_dict["key_app"] = key_app
        if key_org is not UNSET:
            field_dict["key_org"] = key_org
        if key_projects is not UNSET:
            field_dict["key_projects"] = key_projects
        if abuse_hold is not UNSET:
            field_dict["abuse_hold"] = abuse_hold

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.account_abuse_hold import AccountAbuseHold
        from ..models.account_limits import AccountLimits
        from ..models.app_agent_binding import AppAgentBinding
        from ..models.key_org import KeyOrg

        d = dict(src_dict)
        id = d.pop("id")

        email = d.pop("email")

        email_verified = d.pop("email_verified")

        plan = check_account_response_plan(d.pop("plan"))

        status = check_account_response_status(d.pop("status"))

        limits = AccountLimits.from_dict(d.pop("limits"))

        usage_gb_hours = d.pop("usage_gb_hours")

        app_count = d.pop("app_count")

        developer_app_count = d.pop("developer_app_count")

        _created_at = d.pop("created_at", UNSET)
        created_at: datetime.datetime | Unset
        if isinstance(_created_at, Unset):
            created_at = UNSET
        else:
            created_at = datetime.datetime.fromisoformat(_created_at)

        display_name = d.pop("display_name", UNSET)

        _email_verification_grace_ends_at = d.pop("email_verification_grace_ends_at", UNSET)
        email_verification_grace_ends_at: datetime.datetime | Unset
        if isinstance(_email_verification_grace_ends_at, Unset):
            email_verification_grace_ends_at = UNSET
        else:
            email_verification_grace_ends_at = datetime.datetime.fromisoformat(_email_verification_grace_ends_at)

        def _parse_github_install_id(data: object) -> None | str | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(None | str | Unset, data)

        github_install_id = _parse_github_install_id(d.pop("github_install_id", UNSET))

        plan_change_status = d.pop("plan_change_status", UNSET)

        _requested_plan = d.pop("requested_plan", UNSET)
        requested_plan: AccountResponseRequestedPlan | Unset
        if isinstance(_requested_plan, Unset):
            requested_plan = UNSET
        else:
            requested_plan = check_account_response_requested_plan(_requested_plan)

        _effective_at = d.pop("effective_at", UNSET)
        effective_at: datetime.datetime | Unset
        if isinstance(_effective_at, Unset):
            effective_at = UNSET
        else:
            effective_at = datetime.datetime.fromisoformat(_effective_at)

        business_name = d.pop("business_name", UNSET)

        billing_address = d.pop("billing_address", UNSET)

        tax_id = d.pop("tax_id", UNSET)

        key_scopes = cast(list[str], d.pop("key_scopes", UNSET))

        _key_app = d.pop("key_app", UNSET)
        key_app: AppAgentBinding | Unset
        if isinstance(_key_app, Unset):
            key_app = UNSET
        else:
            key_app = AppAgentBinding.from_dict(_key_app)

        _key_org = d.pop("key_org", UNSET)
        key_org: KeyOrg | Unset
        if isinstance(_key_org, Unset):
            key_org = UNSET
        else:
            key_org = KeyOrg.from_dict(_key_org)

        key_projects = cast(list[str], d.pop("key_projects", UNSET))

        _abuse_hold = d.pop("abuse_hold", UNSET)
        abuse_hold: AccountAbuseHold | Unset
        if isinstance(_abuse_hold, Unset):
            abuse_hold = UNSET
        else:
            abuse_hold = AccountAbuseHold.from_dict(_abuse_hold)

        account_response = cls(
            id=id,
            email=email,
            email_verified=email_verified,
            plan=plan,
            status=status,
            limits=limits,
            usage_gb_hours=usage_gb_hours,
            app_count=app_count,
            developer_app_count=developer_app_count,
            created_at=created_at,
            display_name=display_name,
            email_verification_grace_ends_at=email_verification_grace_ends_at,
            github_install_id=github_install_id,
            plan_change_status=plan_change_status,
            requested_plan=requested_plan,
            effective_at=effective_at,
            business_name=business_name,
            billing_address=billing_address,
            tax_id=tax_id,
            key_scopes=key_scopes,
            key_app=key_app,
            key_org=key_org,
            key_projects=key_projects,
            abuse_hold=abuse_hold,
        )

        account_response.additional_properties = d
        return account_response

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
