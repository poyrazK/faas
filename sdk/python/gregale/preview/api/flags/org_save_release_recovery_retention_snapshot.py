from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.org_save_release_recovery_retention_snapshot_follow_up_days import (
    OrgSaveReleaseRecoveryRetentionSnapshotFollowUpDays,
)
from ...models.problem import Problem
from ...models.release_recovery_retention_snapshot import ReleaseRecoveryRetentionSnapshot
from ...models.save_release_recovery_retention_snapshot_request import SaveReleaseRecoveryRetentionSnapshotRequest
from ...types import UNSET, Response


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    review: UUID,
    recovery: UUID,
    *,
    body: SaveReleaseRecoveryRetentionSnapshotRequest,
    activation_id: UUID,
    segment_index: int,
    follow_up_days: OrgSaveReleaseRecoveryRetentionSnapshotFollowUpDays,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    params: dict[str, Any] = {}

    json_activation_id = str(activation_id)
    params["activation_id"] = json_activation_id

    params["segment_index"] = segment_index

    json_follow_up_days: int = follow_up_days
    params["follow_up_days"] = json_follow_up_days

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
            review=quote(str(review), safe=""),
            recovery=quote(str(recovery), safe=""),
        ),
        "params": params,
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ReleaseRecoveryRetentionSnapshot | None:
    if response.status_code == 200:
        response_200 = ReleaseRecoveryRetentionSnapshot.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 402:
        response_402 = Problem.from_dict(response.json())

        return response_402

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

    if response.status_code == 422:
        response_422 = Problem.from_dict(response.json())

        return response_422

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ReleaseRecoveryRetentionSnapshot]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    slug: str,
    environment: str,
    review: UUID,
    recovery: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: SaveReleaseRecoveryRetentionSnapshotRequest,
    activation_id: UUID,
    segment_index: int,
    follow_up_days: OrgSaveReleaseRecoveryRetentionSnapshotFollowUpDays,
) -> Response[Problem | ReleaseRecoveryRetentionSnapshot]:
    """Save the completed fix retention comparison in a company project.

     Keeps the first aggregate capture for this activation, segment and duration. The comparison must
    match the live result and have completed follow-up (PUT /insights/release-
    reviews/{review}/recoveries/{recovery}/validation/retention/snapshot in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        recovery (UUID):
        activation_id (UUID):
        segment_index (int):
        follow_up_days (OrgSaveReleaseRecoveryRetentionSnapshotFollowUpDays):
        body (SaveReleaseRecoveryRetentionSnapshotRequest): Save release recovery retention
            snapshot request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseRecoveryRetentionSnapshot]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        review=review,
        recovery=recovery,
        body=body,
        activation_id=activation_id,
        segment_index=segment_index,
        follow_up_days=follow_up_days,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    environment: str,
    review: UUID,
    recovery: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: SaveReleaseRecoveryRetentionSnapshotRequest,
    activation_id: UUID,
    segment_index: int,
    follow_up_days: OrgSaveReleaseRecoveryRetentionSnapshotFollowUpDays,
) -> Problem | ReleaseRecoveryRetentionSnapshot | None:
    """Save the completed fix retention comparison in a company project.

     Keeps the first aggregate capture for this activation, segment and duration. The comparison must
    match the live result and have completed follow-up (PUT /insights/release-
    reviews/{review}/recoveries/{recovery}/validation/retention/snapshot in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        recovery (UUID):
        activation_id (UUID):
        segment_index (int):
        follow_up_days (OrgSaveReleaseRecoveryRetentionSnapshotFollowUpDays):
        body (SaveReleaseRecoveryRetentionSnapshotRequest): Save release recovery retention
            snapshot request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseRecoveryRetentionSnapshot
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        review=review,
        recovery=recovery,
        client=client,
        body=body,
        activation_id=activation_id,
        segment_index=segment_index,
        follow_up_days=follow_up_days,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    review: UUID,
    recovery: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: SaveReleaseRecoveryRetentionSnapshotRequest,
    activation_id: UUID,
    segment_index: int,
    follow_up_days: OrgSaveReleaseRecoveryRetentionSnapshotFollowUpDays,
) -> Response[Problem | ReleaseRecoveryRetentionSnapshot]:
    """Save the completed fix retention comparison in a company project.

     Keeps the first aggregate capture for this activation, segment and duration. The comparison must
    match the live result and have completed follow-up (PUT /insights/release-
    reviews/{review}/recoveries/{recovery}/validation/retention/snapshot in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        recovery (UUID):
        activation_id (UUID):
        segment_index (int):
        follow_up_days (OrgSaveReleaseRecoveryRetentionSnapshotFollowUpDays):
        body (SaveReleaseRecoveryRetentionSnapshotRequest): Save release recovery retention
            snapshot request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseRecoveryRetentionSnapshot]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        review=review,
        recovery=recovery,
        body=body,
        activation_id=activation_id,
        segment_index=segment_index,
        follow_up_days=follow_up_days,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    review: UUID,
    recovery: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: SaveReleaseRecoveryRetentionSnapshotRequest,
    activation_id: UUID,
    segment_index: int,
    follow_up_days: OrgSaveReleaseRecoveryRetentionSnapshotFollowUpDays,
) -> Problem | ReleaseRecoveryRetentionSnapshot | None:
    """Save the completed fix retention comparison in a company project.

     Keeps the first aggregate capture for this activation, segment and duration. The comparison must
    match the live result and have completed follow-up (PUT /insights/release-
    reviews/{review}/recoveries/{recovery}/validation/retention/snapshot in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        recovery (UUID):
        activation_id (UUID):
        segment_index (int):
        follow_up_days (OrgSaveReleaseRecoveryRetentionSnapshotFollowUpDays):
        body (SaveReleaseRecoveryRetentionSnapshotRequest): Save release recovery retention
            snapshot request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseRecoveryRetentionSnapshot
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            review=review,
            recovery=recovery,
            client=client,
            body=body,
            activation_id=activation_id,
            segment_index=segment_index,
            follow_up_days=follow_up_days,
        )
    ).parsed
