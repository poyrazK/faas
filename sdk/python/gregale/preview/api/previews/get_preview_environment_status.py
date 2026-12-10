from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.preview_environment_status_response import PreviewEnvironmentStatusResponse
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    workload: bool | Unset = False,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["workload"] = workload

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/preview/{slug}/environment".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PreviewEnvironmentStatusResponse | Problem | None:
    if response.status_code == 200:
        response_200 = PreviewEnvironmentStatusResponse.from_dict(response.json())

        return response_200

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
) -> Response[PreviewEnvironmentStatusResponse | Problem]:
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
    workload: bool | Unset = False,
) -> Response[PreviewEnvironmentStatusResponse | Problem]:
    """Read the current-head workload set for a GitHub PR preview.

     By default the slug identifies the root of a recorded GitHub PR preview.
    The response evaluates only preview deployments for the recorded
    commit. It never reports a root as ready while an expected sibling is
    missing, building, failed, or on an older commit. Closed PRs are not
    ready. Developer previews and unrecorded legacy PR previews return 404.
    Requires a deployment-read grant for the named preview.
    The diagnosis reports the failed stage, exact deployment logs, and
    stored application verification for the current head when available.

    Args:
        slug (str):
        workload (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewEnvironmentStatusResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        workload=workload,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    workload: bool | Unset = False,
) -> PreviewEnvironmentStatusResponse | Problem | None:
    """Read the current-head workload set for a GitHub PR preview.

     By default the slug identifies the root of a recorded GitHub PR preview.
    The response evaluates only preview deployments for the recorded
    commit. It never reports a root as ready while an expected sibling is
    missing, building, failed, or on an older commit. Closed PRs are not
    ready. Developer previews and unrecorded legacy PR previews return 404.
    Requires a deployment-read grant for the named preview.
    The diagnosis reports the failed stage, exact deployment logs, and
    stored application verification for the current head when available.

    Args:
        slug (str):
        workload (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewEnvironmentStatusResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        workload=workload,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    workload: bool | Unset = False,
) -> Response[PreviewEnvironmentStatusResponse | Problem]:
    """Read the current-head workload set for a GitHub PR preview.

     By default the slug identifies the root of a recorded GitHub PR preview.
    The response evaluates only preview deployments for the recorded
    commit. It never reports a root as ready while an expected sibling is
    missing, building, failed, or on an older commit. Closed PRs are not
    ready. Developer previews and unrecorded legacy PR previews return 404.
    Requires a deployment-read grant for the named preview.
    The diagnosis reports the failed stage, exact deployment logs, and
    stored application verification for the current head when available.

    Args:
        slug (str):
        workload (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewEnvironmentStatusResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        workload=workload,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    workload: bool | Unset = False,
) -> PreviewEnvironmentStatusResponse | Problem | None:
    """Read the current-head workload set for a GitHub PR preview.

     By default the slug identifies the root of a recorded GitHub PR preview.
    The response evaluates only preview deployments for the recorded
    commit. It never reports a root as ready while an expected sibling is
    missing, building, failed, or on an older commit. Closed PRs are not
    ready. Developer previews and unrecorded legacy PR previews return 404.
    Requires a deployment-read grant for the named preview.
    The diagnosis reports the failed stage, exact deployment logs, and
    stored application verification for the current head when available.

    Args:
        slug (str):
        workload (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewEnvironmentStatusResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            workload=workload,
        )
    ).parsed
