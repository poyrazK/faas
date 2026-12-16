from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.project_image_upload_request import ProjectImageUploadRequest
from ...models.upload_start_response import UploadStartResponse
from ...types import Response


def _get_kwargs(
    organization: str,
    *,
    body: ProjectImageUploadRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/projects/_image-uploads".format(
            organization=quote(str(organization), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | UploadStartResponse | None:
    if response.status_code == 201:
        response_201 = UploadStartResponse.from_dict(response.json())

        return response_201

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 413:
        response_413 = Problem.from_dict(response.json())

        return response_413

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | UploadStartResponse]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    *,
    client: AuthenticatedClient | Client,
    body: ProjectImageUploadRequest,
) -> Response[Problem | UploadStartResponse]:
    """Stage a local image for one service of an organization project apply.

     Opens a resumable image-archive upload session for a Compose service of an organization project that
    `gregale deploy --local-images` supplies from local Docker. Chunks use the /v1/uploads protocol,
    addressed with `upload_id`. The session cannot be committed on its own: the project apply names it
    in `local_images` and deploys it. Requires the local_image_deploys capability.

    Args:
        organization (str):
        body (ProjectImageUploadRequest): Body of POST /v1/projects/_image-uploads: a local image
            staged for one Compose service of a project apply. `total_size` must be within the plan's
            image cap.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | UploadStartResponse]
    """

    kwargs = _get_kwargs(
        organization=organization,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    *,
    client: AuthenticatedClient | Client,
    body: ProjectImageUploadRequest,
) -> Problem | UploadStartResponse | None:
    """Stage a local image for one service of an organization project apply.

     Opens a resumable image-archive upload session for a Compose service of an organization project that
    `gregale deploy --local-images` supplies from local Docker. Chunks use the /v1/uploads protocol,
    addressed with `upload_id`. The session cannot be committed on its own: the project apply names it
    in `local_images` and deploys it. Requires the local_image_deploys capability.

    Args:
        organization (str):
        body (ProjectImageUploadRequest): Body of POST /v1/projects/_image-uploads: a local image
            staged for one Compose service of a project apply. `total_size` must be within the plan's
            image cap.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | UploadStartResponse
    """

    return sync_detailed(
        organization=organization,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    organization: str,
    *,
    client: AuthenticatedClient | Client,
    body: ProjectImageUploadRequest,
) -> Response[Problem | UploadStartResponse]:
    """Stage a local image for one service of an organization project apply.

     Opens a resumable image-archive upload session for a Compose service of an organization project that
    `gregale deploy --local-images` supplies from local Docker. Chunks use the /v1/uploads protocol,
    addressed with `upload_id`. The session cannot be committed on its own: the project apply names it
    in `local_images` and deploys it. Requires the local_image_deploys capability.

    Args:
        organization (str):
        body (ProjectImageUploadRequest): Body of POST /v1/projects/_image-uploads: a local image
            staged for one Compose service of a project apply. `total_size` must be within the plan's
            image cap.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | UploadStartResponse]
    """

    kwargs = _get_kwargs(
        organization=organization,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    *,
    client: AuthenticatedClient | Client,
    body: ProjectImageUploadRequest,
) -> Problem | UploadStartResponse | None:
    """Stage a local image for one service of an organization project apply.

     Opens a resumable image-archive upload session for a Compose service of an organization project that
    `gregale deploy --local-images` supplies from local Docker. Chunks use the /v1/uploads protocol,
    addressed with `upload_id`. The session cannot be committed on its own: the project apply names it
    in `local_images` and deploys it. Requires the local_image_deploys capability.

    Args:
        organization (str):
        body (ProjectImageUploadRequest): Body of POST /v1/projects/_image-uploads: a local image
            staged for one Compose service of a project apply. `total_size` must be within the plan's
            image cap.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | UploadStartResponse
    """

    return (
        await asyncio_detailed(
            organization=organization,
            client=client,
            body=body,
        )
    ).parsed
