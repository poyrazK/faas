from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_diff_api_contract import ReleaseDiffAPIContract
    from ..models.release_diff_baseline import ReleaseDiffBaseline
    from ..models.release_diff_bindings import ReleaseDiffBindings
    from ..models.release_diff_code import ReleaseDiffCode
    from ..models.release_diff_config import ReleaseDiffConfig
    from ..models.release_diff_database import ReleaseDiffDatabase
    from ..models.release_diff_dependencies import ReleaseDiffDependencies
    from ..models.release_diff_feature_flags import ReleaseDiffFeatureFlags
    from ..models.release_diff_field import ReleaseDiffField
    from ..models.release_diff_retained_baseline import ReleaseDiffRetainedBaseline
    from ..models.release_diff_route_policy import ReleaseDiffRoutePolicy
    from ..models.release_diff_side import ReleaseDiffSide


T = TypeVar("T", bound="ReleaseDiff")


@_attrs_define
class ReleaseDiff:
    """What changed between two releases of one app."""

    app: str
    to: ReleaseDiffSide
    """ One of the two compared releases. """
    summary: str
    """ One line, such as "new code, 2 config keys, 5 packages". """
    code: ReleaseDiffCode
    """ How the releases' source and image differ. """
    config: ReleaseDiffConfig
    """ How the effective startup configuration differs by key, or how the retained app configuration revisions
    differ. """
    dependencies: ReleaseDiffDependencies
    """ How the builds' SBOM packages differ. Each list holds at most 100 entries. """
    runtime: list[ReleaseDiffField]
    database: ReleaseDiffDatabase
    """ The releases' command comparison and outcome evidence for the commands that normally run database
    migrations. """
    from_: ReleaseDiffSide | Unset = UNSET
    """ One of the two compared releases. """
    baseline: ReleaseDiffBaseline | Unset = UNSET
    """ How the baseline was chosen. A recorded split can require an explicit baseline selection. """
    retained_baseline: ReleaseDiffRetainedBaseline | Unset = UNSET
    """ Evidence available from an activation receipt after its baseline deployment has been pruned. """
    bindings: ReleaseDiffBindings | Unset = UNSET
    """ Managed PostgreSQL bindings delivered to the primary workload and the migration task. """
    api_contract: ReleaseDiffAPIContract | Unset = UNSET
    """ Declared HTTP contract changes for the exact selected deployment pair. """
    route_policy: ReleaseDiffRoutePolicy | Unset = UNSET
    """ A redacted comparison of the app-owned gateway rules captured for the selected deployments. """
    feature_flags: ReleaseDiffFeatureFlags | Unset = UNSET
    """ Redacted changes to the published flag bundles pinned at first traffic for the selected deployments. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        to = self.to.to_dict()

        summary = self.summary

        code = self.code.to_dict()

        config = self.config.to_dict()

        dependencies = self.dependencies.to_dict()

        runtime = []
        for runtime_item_data in self.runtime:
            runtime_item = runtime_item_data.to_dict()
            runtime.append(runtime_item)

        database = self.database.to_dict()

        from_: dict[str, Any] | Unset = UNSET
        if not isinstance(self.from_, Unset):
            from_ = self.from_.to_dict()

        baseline: dict[str, Any] | Unset = UNSET
        if not isinstance(self.baseline, Unset):
            baseline = self.baseline.to_dict()

        retained_baseline: dict[str, Any] | Unset = UNSET
        if not isinstance(self.retained_baseline, Unset):
            retained_baseline = self.retained_baseline.to_dict()

        bindings: dict[str, Any] | Unset = UNSET
        if not isinstance(self.bindings, Unset):
            bindings = self.bindings.to_dict()

        api_contract: dict[str, Any] | Unset = UNSET
        if not isinstance(self.api_contract, Unset):
            api_contract = self.api_contract.to_dict()

        route_policy: dict[str, Any] | Unset = UNSET
        if not isinstance(self.route_policy, Unset):
            route_policy = self.route_policy.to_dict()

        feature_flags: dict[str, Any] | Unset = UNSET
        if not isinstance(self.feature_flags, Unset):
            feature_flags = self.feature_flags.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "to": to,
                "summary": summary,
                "code": code,
                "config": config,
                "dependencies": dependencies,
                "runtime": runtime,
                "database": database,
            }
        )
        if from_ is not UNSET:
            field_dict["from"] = from_
        if baseline is not UNSET:
            field_dict["baseline"] = baseline
        if retained_baseline is not UNSET:
            field_dict["retained_baseline"] = retained_baseline
        if bindings is not UNSET:
            field_dict["bindings"] = bindings
        if api_contract is not UNSET:
            field_dict["api_contract"] = api_contract
        if route_policy is not UNSET:
            field_dict["route_policy"] = route_policy
        if feature_flags is not UNSET:
            field_dict["feature_flags"] = feature_flags

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff_api_contract import ReleaseDiffAPIContract
        from ..models.release_diff_baseline import ReleaseDiffBaseline
        from ..models.release_diff_bindings import ReleaseDiffBindings
        from ..models.release_diff_code import ReleaseDiffCode
        from ..models.release_diff_config import ReleaseDiffConfig
        from ..models.release_diff_database import ReleaseDiffDatabase
        from ..models.release_diff_dependencies import ReleaseDiffDependencies
        from ..models.release_diff_feature_flags import ReleaseDiffFeatureFlags
        from ..models.release_diff_field import ReleaseDiffField
        from ..models.release_diff_retained_baseline import ReleaseDiffRetainedBaseline
        from ..models.release_diff_route_policy import ReleaseDiffRoutePolicy
        from ..models.release_diff_side import ReleaseDiffSide

        d = dict(src_dict)
        app = d.pop("app")

        to = ReleaseDiffSide.from_dict(d.pop("to"))

        summary = d.pop("summary")

        code = ReleaseDiffCode.from_dict(d.pop("code"))

        config = ReleaseDiffConfig.from_dict(d.pop("config"))

        dependencies = ReleaseDiffDependencies.from_dict(d.pop("dependencies"))

        runtime = []
        _runtime = d.pop("runtime")
        for runtime_item_data in _runtime:
            runtime_item = ReleaseDiffField.from_dict(runtime_item_data)

            runtime.append(runtime_item)

        database = ReleaseDiffDatabase.from_dict(d.pop("database"))

        _from_ = d.pop("from", UNSET)
        from_: ReleaseDiffSide | Unset
        if isinstance(_from_, Unset):
            from_ = UNSET
        else:
            from_ = ReleaseDiffSide.from_dict(_from_)

        _baseline = d.pop("baseline", UNSET)
        baseline: ReleaseDiffBaseline | Unset
        if isinstance(_baseline, Unset):
            baseline = UNSET
        else:
            baseline = ReleaseDiffBaseline.from_dict(_baseline)

        _retained_baseline = d.pop("retained_baseline", UNSET)
        retained_baseline: ReleaseDiffRetainedBaseline | Unset
        if isinstance(_retained_baseline, Unset):
            retained_baseline = UNSET
        else:
            retained_baseline = ReleaseDiffRetainedBaseline.from_dict(
                _retained_baseline
            )

        _bindings = d.pop("bindings", UNSET)
        bindings: ReleaseDiffBindings | Unset
        if isinstance(_bindings, Unset):
            bindings = UNSET
        else:
            bindings = ReleaseDiffBindings.from_dict(_bindings)

        _api_contract = d.pop("api_contract", UNSET)
        api_contract: ReleaseDiffAPIContract | Unset
        if isinstance(_api_contract, Unset):
            api_contract = UNSET
        else:
            api_contract = ReleaseDiffAPIContract.from_dict(_api_contract)

        _route_policy = d.pop("route_policy", UNSET)
        route_policy: ReleaseDiffRoutePolicy | Unset
        if isinstance(_route_policy, Unset):
            route_policy = UNSET
        else:
            route_policy = ReleaseDiffRoutePolicy.from_dict(_route_policy)

        _feature_flags = d.pop("feature_flags", UNSET)
        feature_flags: ReleaseDiffFeatureFlags | Unset
        if isinstance(_feature_flags, Unset):
            feature_flags = UNSET
        else:
            feature_flags = ReleaseDiffFeatureFlags.from_dict(_feature_flags)

        release_diff = cls(
            app=app,
            to=to,
            summary=summary,
            code=code,
            config=config,
            dependencies=dependencies,
            runtime=runtime,
            database=database,
            from_=from_,
            baseline=baseline,
            retained_baseline=retained_baseline,
            bindings=bindings,
            api_contract=api_contract,
            route_policy=route_policy,
            feature_flags=feature_flags,
        )

        release_diff.additional_properties = d
        return release_diff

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
