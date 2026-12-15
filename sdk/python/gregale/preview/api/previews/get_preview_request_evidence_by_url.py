from http import HTTPStatus
from typing import Any

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.preview_request_evidence import PreviewRequestEvidence
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    *,
    url_query: str,
    request_id: str | Unset = UNSET,
    allowed_app_id: list[str] | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["url"] = url_query

    params["request_id"] = request_id

    json_allowed_app_id: list[str] | Unset = UNSET
    if not isinstance(allowed_app_id, Unset):
        json_allowed_app_id = allowed_app_id

    params["allowed_app_id"] = json_allowed_app_id

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/previews/request-evidence",
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PreviewRequestEvidence | Problem | None:
    if response.status_code == 200:
        response_200 = PreviewRequestEvidence.from_dict(response.json())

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

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[PreviewRequestEvidence | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient | Client,
    url_query: str,
    request_id: str | Unset = UNSET,
    allowed_app_id: list[str] | Unset = UNSET,
) -> Response[PreviewRequestEvidence | Problem]:
    """Read an exact retained preview request from a signed-in evidence link or managed preview URL.

     A signed-in dashboard evidence link identifies the original request
    and its deployment. Alternatively pass a managed preview URL and its
    public request ID. An exact preview hostname must name the original
    release. Requires log access for the preview's production parent and
    workload, and a debugger-enabled plan.

    Args:
        url_query (str):
        request_id (str | Unset):
        allowed_app_id (list[str] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewRequestEvidence | Problem]
    """

    kwargs = _get_kwargs(
        url_query=url_query,
        request_id=request_id,
        allowed_app_id=allowed_app_id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    *,
    client: AuthenticatedClient | Client,
    url_query: str,
    request_id: str | Unset = UNSET,
    allowed_app_id: list[str] | Unset = UNSET,
) -> PreviewRequestEvidence | Problem | None:
    """Read an exact retained preview request from a signed-in evidence link or managed preview URL.

     A signed-in dashboard evidence link identifies the original request
    and its deployment. Alternatively pass a managed preview URL and its
    public request ID. An exact preview hostname must name the original
    release. Requires log access for the preview's production parent and
    workload, and a debugger-enabled plan.

    Args:
        url_query (str):
        request_id (str | Unset):
        allowed_app_id (list[str] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewRequestEvidence | Problem
    """

    return sync_detailed(
        client=client,
        url_query=url_query,
        request_id=request_id,
        allowed_app_id=allowed_app_id,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
    url_query: str,
    request_id: str | Unset = UNSET,
    allowed_app_id: list[str] | Unset = UNSET,
) -> Response[PreviewRequestEvidence | Problem]:
    """Read an exact retained preview request from a signed-in evidence link or managed preview URL.

     A signed-in dashboard evidence link identifies the original request
    and its deployment. Alternatively pass a managed preview URL and its
    public request ID. An exact preview hostname must name the original
    release. Requires log access for the preview's production parent and
    workload, and a debugger-enabled plan.

    Args:
        url_query (str):
        request_id (str | Unset):
        allowed_app_id (list[str] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewRequestEvidence | Problem]
    """

    kwargs = _get_kwargs(
        url_query=url_query,
        request_id=request_id,
        allowed_app_id=allowed_app_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
    url_query: str,
    request_id: str | Unset = UNSET,
    allowed_app_id: list[str] | Unset = UNSET,
) -> PreviewRequestEvidence | Problem | None:
    """Read an exact retained preview request from a signed-in evidence link or managed preview URL.

     A signed-in dashboard evidence link identifies the original request
    and its deployment. Alternatively pass a managed preview URL and its
    public request ID. An exact preview hostname must name the original
    release. Requires log access for the preview's production parent and
    workload, and a debugger-enabled plan.

    Args:
        url_query (str):
        request_id (str | Unset):
        allowed_app_id (list[str] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewRequestEvidence | Problem
    """

    return (
        await asyncio_detailed(
            client=client,
            url_query=url_query,
            request_id=request_id,
            allowed_app_id=allowed_app_id,
        )
    ).parsed
