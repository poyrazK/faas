from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.preview_production_handoff import PreviewProductionHandoff
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    repository: str | Unset = UNSET,
    verification_path: str | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["repository"] = repository

    params["verification_path"] = verification_path

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/preview/{slug}/production".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PreviewProductionHandoff | Problem | None:
    if response.status_code == 200:
        response_200 = PreviewProductionHandoff.from_dict(response.json())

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

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[PreviewProductionHandoff | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    repository: str | Unset = UNSET,
    verification_path: str | Unset = UNSET,
) -> Response[PreviewProductionHandoff | Problem]:
    """Follow a recorded PR preview to its staged production deployment.

     Requires read access to the production app. Returns the confirmed merge, preview evidence, and exact
    staged production release. Recorded single-app merges remain readable after preview teardown.

    Args:
        slug (str):
        repository (str | Unset):
        verification_path (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewProductionHandoff | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        repository=repository,
        verification_path=verification_path,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    repository: str | Unset = UNSET,
    verification_path: str | Unset = UNSET,
) -> PreviewProductionHandoff | Problem | None:
    """Follow a recorded PR preview to its staged production deployment.

     Requires read access to the production app. Returns the confirmed merge, preview evidence, and exact
    staged production release. Recorded single-app merges remain readable after preview teardown.

    Args:
        slug (str):
        repository (str | Unset):
        verification_path (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewProductionHandoff | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        repository=repository,
        verification_path=verification_path,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    repository: str | Unset = UNSET,
    verification_path: str | Unset = UNSET,
) -> Response[PreviewProductionHandoff | Problem]:
    """Follow a recorded PR preview to its staged production deployment.

     Requires read access to the production app. Returns the confirmed merge, preview evidence, and exact
    staged production release. Recorded single-app merges remain readable after preview teardown.

    Args:
        slug (str):
        repository (str | Unset):
        verification_path (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewProductionHandoff | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        repository=repository,
        verification_path=verification_path,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    repository: str | Unset = UNSET,
    verification_path: str | Unset = UNSET,
) -> PreviewProductionHandoff | Problem | None:
    """Follow a recorded PR preview to its staged production deployment.

     Requires read access to the production app. Returns the confirmed merge, preview evidence, and exact
    staged production release. Recorded single-app merges remain readable after preview teardown.

    Args:
        slug (str):
        repository (str | Unset):
        verification_path (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewProductionHandoff | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            repository=repository,
            verification_path=verification_path,
        )
    ).parsed
