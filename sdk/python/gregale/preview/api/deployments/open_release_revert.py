from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.open_release_revert_request import OpenReleaseRevertRequest
from ...models.problem import Problem
from ...models.release_revert import ReleaseRevert
from ...types import UNSET, Response, Unset


def _get_kwargs(
    id: str,
    *,
    body: OpenReleaseRevertRequest,
    idempotency_key: str | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}
    if not isinstance(idempotency_key, Unset):
        headers["Idempotency-Key"] = idempotency_key

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/deployments/{id}/release-cause/revert".format(
            id=quote(str(id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ReleaseRevert | None:
    if response.status_code == 200:
        response_200 = ReleaseRevert.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if response.status_code == 502:
        response_502 = Problem.from_dict(response.json())

        return response_502

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ReleaseRevert]:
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
    body: OpenReleaseRevertRequest,
    idempotency_key: str | Unset = UNSET,
) -> Response[Problem | ReleaseRevert]:
    """Open a draft pull request that undoes one change of a release.

     Puts the files the change touched back to their earlier versions, on a new branch from the project's
    production branch. Refused when later commits changed the same files. Nothing is merged. Asking
    again returns the same pull request.

    Args:
        id (str):
        idempotency_key (str | Unset):
        body (OpenReleaseRevertRequest): The change to revert.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseRevert]
    """

    kwargs = _get_kwargs(
        id=id,
        body=body,
        idempotency_key=idempotency_key,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: OpenReleaseRevertRequest,
    idempotency_key: str | Unset = UNSET,
) -> Problem | ReleaseRevert | None:
    """Open a draft pull request that undoes one change of a release.

     Puts the files the change touched back to their earlier versions, on a new branch from the project's
    production branch. Refused when later commits changed the same files. Nothing is merged. Asking
    again returns the same pull request.

    Args:
        id (str):
        idempotency_key (str | Unset):
        body (OpenReleaseRevertRequest): The change to revert.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseRevert
    """

    return sync_detailed(
        id=id,
        client=client,
        body=body,
        idempotency_key=idempotency_key,
    ).parsed


async def asyncio_detailed(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: OpenReleaseRevertRequest,
    idempotency_key: str | Unset = UNSET,
) -> Response[Problem | ReleaseRevert]:
    """Open a draft pull request that undoes one change of a release.

     Puts the files the change touched back to their earlier versions, on a new branch from the project's
    production branch. Refused when later commits changed the same files. Nothing is merged. Asking
    again returns the same pull request.

    Args:
        id (str):
        idempotency_key (str | Unset):
        body (OpenReleaseRevertRequest): The change to revert.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseRevert]
    """

    kwargs = _get_kwargs(
        id=id,
        body=body,
        idempotency_key=idempotency_key,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: OpenReleaseRevertRequest,
    idempotency_key: str | Unset = UNSET,
) -> Problem | ReleaseRevert | None:
    """Open a draft pull request that undoes one change of a release.

     Puts the files the change touched back to their earlier versions, on a new branch from the project's
    production branch. Refused when later commits changed the same files. Nothing is merged. Asking
    again returns the same pull request.

    Args:
        id (str):
        idempotency_key (str | Unset):
        body (OpenReleaseRevertRequest): The change to revert.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseRevert
    """

    return (
        await asyncio_detailed(
            id=id,
            client=client,
            body=body,
            idempotency_key=idempotency_key,
        )
    ).parsed
