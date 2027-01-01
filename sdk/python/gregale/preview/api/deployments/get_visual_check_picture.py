from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.get_visual_check_picture_picture import (
    GetVisualCheckPicturePicture,
)
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    id: str,
    page: int,
    picture: GetVisualCheckPicturePicture,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/deployments/{id}/visual-check/pages/{page}/{picture}".format(
            id=quote(str(id), safe=""),
            page=quote(str(page), safe=""),
            picture=quote(str(picture), safe=""),
        ),
    }

    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Problem | None:
    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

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


def _build_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Response[Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    id: str,
    page: int,
    picture: GetVisualCheckPicturePicture,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem]:
    """Download a picture of a checked page.

     A JPEG of the whole page. `difference` is the page in the new release with what changed in red.
    Pictures are deleted 30 days after the check once the release no longer serves.

    Args:
        id (str):
        page (int):
        picture (GetVisualCheckPicturePicture):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        page=page,
        picture=picture,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: str,
    page: int,
    picture: GetVisualCheckPicturePicture,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | None:
    """Download a picture of a checked page.

     A JPEG of the whole page. `difference` is the page in the new release with what changed in red.
    Pictures are deleted 30 days after the check once the release no longer serves.

    Args:
        id (str):
        page (int):
        picture (GetVisualCheckPicturePicture):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem
    """

    return sync_detailed(
        id=id,
        page=page,
        picture=picture,
        client=client,
    ).parsed


async def asyncio_detailed(
    id: str,
    page: int,
    picture: GetVisualCheckPicturePicture,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem]:
    """Download a picture of a checked page.

     A JPEG of the whole page. `difference` is the page in the new release with what changed in red.
    Pictures are deleted 30 days after the check once the release no longer serves.

    Args:
        id (str):
        page (int):
        picture (GetVisualCheckPicturePicture):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        page=page,
        picture=picture,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: str,
    page: int,
    picture: GetVisualCheckPicturePicture,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | None:
    """Download a picture of a checked page.

     A JPEG of the whole page. `difference` is the page in the new release with what changed in red.
    Pictures are deleted 30 days after the check once the release no longer serves.

    Args:
        id (str):
        page (int):
        picture (GetVisualCheckPicturePicture):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem
    """

    return (
        await asyncio_detailed(
            id=id,
            page=page,
            picture=picture,
            client=client,
        )
    ).parsed
