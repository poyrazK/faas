from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.release_event_recovery_preview import ReleaseEventRecoveryPreview
from ...types import UNSET, Response, Unset


def _get_kwargs(
    id: str,
    *,
    subscription_id: UUID | Unset = UNSET,
    after: str | Unset = UNSET,
    limit: int | Unset = 50,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_subscription_id: str | Unset = UNSET
    if not isinstance(subscription_id, Unset):
        json_subscription_id = str(subscription_id)
    params["subscription_id"] = json_subscription_id

    params["after"] = after

    params["limit"] = limit

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/deployments/{id}/event-recovery".format(
            id=quote(str(id), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ReleaseEventRecoveryPreview | None:
    if response.status_code == 200:
        response_200 = ReleaseEventRecoveryPreview.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ReleaseEventRecoveryPreview]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    subscription_id: UUID | Unset = UNSET,
    after: str | Unset = UNSET,
    limit: int | Unset = 50,
) -> Response[Problem | ReleaseEventRecoveryPreview]:
    """Preview missed deliveries from a rolled-back release.

     Scans retained receipts accepted between recorded subscription cutover and rollback. The
    predecessor's subscription set must still be serving.

    Args:
        id (str):
        subscription_id (UUID | Unset):
        after (str | Unset):
        limit (int | Unset):  Default: 50.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseEventRecoveryPreview]
    """

    kwargs = _get_kwargs(
        id=id,
        subscription_id=subscription_id,
        after=after,
        limit=limit,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    subscription_id: UUID | Unset = UNSET,
    after: str | Unset = UNSET,
    limit: int | Unset = 50,
) -> Problem | ReleaseEventRecoveryPreview | None:
    """Preview missed deliveries from a rolled-back release.

     Scans retained receipts accepted between recorded subscription cutover and rollback. The
    predecessor's subscription set must still be serving.

    Args:
        id (str):
        subscription_id (UUID | Unset):
        after (str | Unset):
        limit (int | Unset):  Default: 50.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseEventRecoveryPreview
    """

    return sync_detailed(
        id=id,
        client=client,
        subscription_id=subscription_id,
        after=after,
        limit=limit,
    ).parsed


async def asyncio_detailed(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    subscription_id: UUID | Unset = UNSET,
    after: str | Unset = UNSET,
    limit: int | Unset = 50,
) -> Response[Problem | ReleaseEventRecoveryPreview]:
    """Preview missed deliveries from a rolled-back release.

     Scans retained receipts accepted between recorded subscription cutover and rollback. The
    predecessor's subscription set must still be serving.

    Args:
        id (str):
        subscription_id (UUID | Unset):
        after (str | Unset):
        limit (int | Unset):  Default: 50.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseEventRecoveryPreview]
    """

    kwargs = _get_kwargs(
        id=id,
        subscription_id=subscription_id,
        after=after,
        limit=limit,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    subscription_id: UUID | Unset = UNSET,
    after: str | Unset = UNSET,
    limit: int | Unset = 50,
) -> Problem | ReleaseEventRecoveryPreview | None:
    """Preview missed deliveries from a rolled-back release.

     Scans retained receipts accepted between recorded subscription cutover and rollback. The
    predecessor's subscription set must still be serving.

    Args:
        id (str):
        subscription_id (UUID | Unset):
        after (str | Unset):
        limit (int | Unset):  Default: 50.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseEventRecoveryPreview
    """

    return (
        await asyncio_detailed(
            id=id,
            client=client,
            subscription_id=subscription_id,
            after=after,
            limit=limit,
        )
    ).parsed
