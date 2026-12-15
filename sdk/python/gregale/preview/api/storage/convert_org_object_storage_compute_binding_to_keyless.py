from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ...client import AuthenticatedClient, Client
from ...models.object_storage_compute_binding import ObjectStorageComputeBinding
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    organization: str,
    slug: str,
    bucket: UUID,
    binding: UUID,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/apps/{slug}/buckets/{bucket}/compute-bindings/{binding}/keyless".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            bucket=quote(str(bucket), safe=""),
            binding=quote(str(binding), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ObjectStorageComputeBinding | Problem:
    if response.status_code == 200:
        response_200 = ObjectStorageComputeBinding.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ObjectStorageComputeBinding | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    slug: str,
    bucket: UUID,
    binding: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[ObjectStorageComputeBinding | Problem]:
    """Switch an organization application bucket binding to keyless credentials

     Owners and admins can switch application bindings. Requires the corresponding storage scope and
    current organization membership. Replaces the binding's two key variables with
    PREFIX_CREDENTIALS_URI and delivers them with a rolling runtime refresh; the previous key keeps
    working until old instances drain. Preview.

    Args:
        organization (str):
        slug (str):
        bucket (UUID):
        binding (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ObjectStorageComputeBinding | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        bucket=bucket,
        binding=binding,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    bucket: UUID,
    binding: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> ObjectStorageComputeBinding | Problem | None:
    """Switch an organization application bucket binding to keyless credentials

     Owners and admins can switch application bindings. Requires the corresponding storage scope and
    current organization membership. Replaces the binding's two key variables with
    PREFIX_CREDENTIALS_URI and delivers them with a rolling runtime refresh; the previous key keeps
    working until old instances drain. Preview.

    Args:
        organization (str):
        slug (str):
        bucket (UUID):
        binding (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ObjectStorageComputeBinding | Problem
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        bucket=bucket,
        binding=binding,
        client=client,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    bucket: UUID,
    binding: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[ObjectStorageComputeBinding | Problem]:
    """Switch an organization application bucket binding to keyless credentials

     Owners and admins can switch application bindings. Requires the corresponding storage scope and
    current organization membership. Replaces the binding's two key variables with
    PREFIX_CREDENTIALS_URI and delivers them with a rolling runtime refresh; the previous key keeps
    working until old instances drain. Preview.

    Args:
        organization (str):
        slug (str):
        bucket (UUID):
        binding (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ObjectStorageComputeBinding | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        bucket=bucket,
        binding=binding,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    bucket: UUID,
    binding: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> ObjectStorageComputeBinding | Problem | None:
    """Switch an organization application bucket binding to keyless credentials

     Owners and admins can switch application bindings. Requires the corresponding storage scope and
    current organization membership. Replaces the binding's two key variables with
    PREFIX_CREDENTIALS_URI and delivers them with a rolling runtime refresh; the previous key keeps
    working until old instances drain. Preview.

    Args:
        organization (str):
        slug (str):
        bucket (UUID):
        binding (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ObjectStorageComputeBinding | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            bucket=bucket,
            binding=binding,
            client=client,
        )
    ).parsed
