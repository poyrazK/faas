"""An E2B-compatible client for Gregale sandbox sessions (ADR-20261027090013 §12).

Written from E2B's public documentation; it copies no E2B code and is not
affiliated with E2B. Not published until sandbox sessions launch.
"""

from .aio import AsyncCommandHandle, AsyncCommands, AsyncFilesystem, AsyncPty, AsyncSandbox, AsyncSandboxPaginator, AsyncSnapshotPaginator, AsyncTemplate, AsyncVolume, AsyncWatchHandle
from .api import DEFAULT_API_BASE, ApiError
from .charts import (
    BarChart,
    BarData,
    BoxAndWhiskerChart,
    BoxAndWhiskerData,
    Chart,
    ChartType,
    LineChart,
    PieChart,
    PieData,
    PointData,
    ScatterChart,
    SuperChart,
)
from .code import Context, Execution, ExecutionError, Logs, OutputMessage, Result
from .commands import CommandHandle, Commands, ProcessInfo, Pty, PtySize
from .desktop import DESKTOP_VIEW_ONLY_PORT, DESKTOP_VIEW_PORT, Desktop, DesktopStream
from .errors import (
    AuthenticationException,
    CommandExitException,
    CommandResult,
    InvalidArgumentException,
    NotEnoughSpaceException,
    NotFoundException,
    RateLimitException,
    SandboxException,
    SandboxNotFoundException,
    SyncConflictException,
    TimeoutException,
    UnsupportedException,
    VolumeVersionBehindException,
)
from .filesystem import (
    OUTSIDE_MAX_BYTES,
    WORKSPACE,
    EntryInfo,
    FilesystemEvent,
    FilesystemEventType,
    FileType,
    Filesystem,
    WatchHandle,
    WriteEntry,
    WriteInfo,
)
from .sync import SYNC_MAX_ENTRIES, SYNC_MAX_TRANSFER_BYTES, SyncPlannedOp, SyncResult, SyncSide
from .syncrun import RunSyncedResult
from .syncwatch import SyncWatch
from .transfer import TransferChange, TransferConflict, TransferResult
from .synckeep import KeptSync, UndoSyncResult, kept_syncs, undo_sync
from .template import TEMPLATE_CONTEXT_MAX_BYTES, Template
from .volume import Volume
from .wsync import BulkDelete as SyncBulkDelete
from .wsync import Conflict as SyncConflict
from .wsync import Selected as SyncSelected
from .wsync import Skipped as SyncSkipped
from .sandbox import BrowserEndpoint, CheckpointInfo, Sandbox, SandboxInfo, SandboxMetrics, SandboxPaginator, SandboxQuery, SandboxState, SnapshotInfo, SnapshotPaginator, VolumeAttach

__all__ = [
    "DEFAULT_API_BASE",
    "DESKTOP_VIEW_ONLY_PORT",
    "DESKTOP_VIEW_PORT",
    "OUTSIDE_MAX_BYTES",
    "WORKSPACE",
    "ApiError",
    "AsyncCommandHandle",
    "AsyncCommands",
    "AsyncFilesystem",
    "AsyncPty",
    "AsyncSandbox",
    "AsyncSandboxPaginator",
    "AsyncSnapshotPaginator",
    "AsyncTemplate",
    "AsyncVolume",
    "AsyncWatchHandle",
    "AuthenticationException",
    "BarChart",
    "BarData",
    "BoxAndWhiskerChart",
    "BoxAndWhiskerData",
    "BrowserEndpoint",
    "Chart",
    "ChartType",
    "CommandExitException",
    "CommandHandle",
    "CommandResult",
    "Commands",
    "Desktop",
    "DesktopStream",
    "EntryInfo",
    "FileType",
    "Filesystem",
    "FilesystemEvent",
    "FilesystemEventType",
    "LineChart",
    "PieChart",
    "PieData",
    "PointData",
    "ScatterChart",
    "SnapshotPaginator",
    "SuperChart",
    "WatchHandle",
    "InvalidArgumentException",
    "NotEnoughSpaceException",
    "NotFoundException",
    "ProcessInfo",
    "Context",
    "Execution",
    "ExecutionError",
    "Logs",
    "OutputMessage",
    "Result",
    "Pty",
    "PtySize",
    "RateLimitException",
    "RunSyncedResult",
    "Sandbox",
    "SandboxException",
    "SandboxInfo",
    "SandboxMetrics",
    "SandboxNotFoundException",
    "SandboxPaginator",
    "SandboxQuery",
    "SandboxState",
    "SnapshotInfo",
    "SYNC_MAX_ENTRIES",
    "SYNC_MAX_TRANSFER_BYTES",
    "KeptSync",
    "SyncBulkDelete",
    "SyncConflict",
    "SyncConflictException",
    "SyncPlannedOp",
    "SyncResult",
    "SyncSelected",
    "SyncSkipped",
    "SyncSide",
    "SyncWatch",
    "CheckpointInfo",
    "TEMPLATE_CONTEXT_MAX_BYTES",
    "Template",
    "TransferChange",
    "TransferConflict",
    "TransferResult",
    "UndoSyncResult",
    "Volume",
    "kept_syncs",
    "undo_sync",
    "VolumeAttach",
    "TimeoutException",
    "UnsupportedException",
    "VolumeVersionBehindException",
    "WriteEntry",
    "WriteInfo",
]
