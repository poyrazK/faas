from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.set_binding_release_policy_request_mode import (
    SetBindingReleasePolicyRequestMode,
    check_set_binding_release_policy_request_mode,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.object_storage_release_requirements import ObjectStorageReleaseRequirements
    from ..models.queue_release_requirements import QueueReleaseRequirements
    from ..models.set_binding_release_policy_request_environment_object_storage_probes import (
        SetBindingReleasePolicyRequestEnvironmentObjectStorageProbes,
    )


T = TypeVar("T", bound="SetBindingReleasePolicyRequest")


@_attrs_define
class SetBindingReleasePolicyRequest:
    """Compare-and-set binding release enforcement for one deployment scope, including evidence age, application
    acknowledgements and an explicit change reason.

    """

    mode: SetBindingReleasePolicyRequestMode
    expected_revision: int
    environment_object_storage_probes: SetBindingReleasePolicyRequestEnvironmentObjectStorageProbes | Unset = UNSET
    """Private checked probe inputs by managed binding prefix for GitOps environment qualification. Each supplied
    probe must match its unexpired restored-object storage requirement."""
    queue_requirements: QueueReleaseRequirements | Unset = UNSET
    """Binding name to explicit required queue evidence. Names match ^[a-z][a-z0-9-]{0,62}$. consumer_readiness
    requires one enabled push consumer with a healthy poll no older than thirty seconds; connectivity coverage
    remains partial."""
    object_storage_requirements: ObjectStorageReleaseRequirements | Unset = UNSET
    """Managed environment prefix to required canary in the selected scope. Prefixes match ^[A-Z][A-Z0-9_]{0,47}$.
    read covers listing; read_write requires byte transfer; write and read_write require successful cleanup. A
    restored requirement records the reviewed probe fingerprint and expiry."""
    max_verification_age: str | Unset = "10m"
    """Whole-second Go duration between 1s and 24h."""
    require_application_ack: bool | Unset = False
    reason: str | Unset = UNSET
    """Required for off mode; single line, at most 256 UTF-8 bytes."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        mode: str = self.mode

        expected_revision = self.expected_revision

        environment_object_storage_probes: dict[str, Any] | Unset = UNSET
        if not isinstance(self.environment_object_storage_probes, Unset):
            environment_object_storage_probes = self.environment_object_storage_probes.to_dict()

        queue_requirements: dict[str, Any] | Unset = UNSET
        if not isinstance(self.queue_requirements, Unset):
            queue_requirements = self.queue_requirements.to_dict()

        object_storage_requirements: dict[str, Any] | Unset = UNSET
        if not isinstance(self.object_storage_requirements, Unset):
            object_storage_requirements = self.object_storage_requirements.to_dict()

        max_verification_age = self.max_verification_age

        require_application_ack = self.require_application_ack

        reason = self.reason

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "mode": mode,
                "expected_revision": expected_revision,
            }
        )
        if environment_object_storage_probes is not UNSET:
            field_dict["environment_object_storage_probes"] = environment_object_storage_probes
        if queue_requirements is not UNSET:
            field_dict["queue_requirements"] = queue_requirements
        if object_storage_requirements is not UNSET:
            field_dict["object_storage_requirements"] = object_storage_requirements
        if max_verification_age is not UNSET:
            field_dict["max_verification_age"] = max_verification_age
        if require_application_ack is not UNSET:
            field_dict["require_application_ack"] = require_application_ack
        if reason is not UNSET:
            field_dict["reason"] = reason

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.object_storage_release_requirements import ObjectStorageReleaseRequirements
        from ..models.queue_release_requirements import QueueReleaseRequirements
        from ..models.set_binding_release_policy_request_environment_object_storage_probes import (
            SetBindingReleasePolicyRequestEnvironmentObjectStorageProbes,
        )

        d = dict(src_dict)
        mode = check_set_binding_release_policy_request_mode(d.pop("mode"))

        expected_revision = d.pop("expected_revision")

        _environment_object_storage_probes = d.pop("environment_object_storage_probes", UNSET)
        environment_object_storage_probes: SetBindingReleasePolicyRequestEnvironmentObjectStorageProbes | Unset
        if isinstance(_environment_object_storage_probes, Unset):
            environment_object_storage_probes = UNSET
        else:
            environment_object_storage_probes = SetBindingReleasePolicyRequestEnvironmentObjectStorageProbes.from_dict(
                _environment_object_storage_probes
            )

        _queue_requirements = d.pop("queue_requirements", UNSET)
        queue_requirements: QueueReleaseRequirements | Unset
        if isinstance(_queue_requirements, Unset):
            queue_requirements = UNSET
        else:
            queue_requirements = QueueReleaseRequirements.from_dict(_queue_requirements)

        _object_storage_requirements = d.pop("object_storage_requirements", UNSET)
        object_storage_requirements: ObjectStorageReleaseRequirements | Unset
        if isinstance(_object_storage_requirements, Unset):
            object_storage_requirements = UNSET
        else:
            object_storage_requirements = ObjectStorageReleaseRequirements.from_dict(_object_storage_requirements)

        max_verification_age = d.pop("max_verification_age", UNSET)

        require_application_ack = d.pop("require_application_ack", UNSET)

        reason = d.pop("reason", UNSET)

        set_binding_release_policy_request = cls(
            mode=mode,
            expected_revision=expected_revision,
            environment_object_storage_probes=environment_object_storage_probes,
            queue_requirements=queue_requirements,
            object_storage_requirements=object_storage_requirements,
            max_verification_age=max_verification_age,
            require_application_ack=require_application_ack,
            reason=reason,
        )

        set_binding_release_policy_request.additional_properties = d
        return set_binding_release_policy_request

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
