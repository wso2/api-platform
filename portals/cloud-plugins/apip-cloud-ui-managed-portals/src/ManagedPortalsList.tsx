/*
 * Copyright (c) 2026, WSO2 LLC (http://www.wso2.com). All Rights Reserved.
 *
 * This software is the property of WSO2 LLC and its suppliers, if any.
 * Dissemination of any information or reproduction of any material contained
 * herein in any form is strictly forbidden, unless permitted by WSO2 expressly.
 * You may not alter or remove any copyright or other notice from copies of this content.
 */

import { useEffect, useMemo, useState } from "react";
import {
  Alert,
  Avatar,
  Box,
  Button,
  Card,
  CardContent,
  Chip,
  CircularProgress,
  Dialog,
  DialogActions,
  DialogContent,
  DialogContentText,
  DialogTitle,
  Grid,
  IconButton,
  InputAdornment,
  PageContent,
  PageTitle,
  Stack,
  TextField,
  Tooltip,
  Typography,
} from "@wso2/oxygen-ui";
import {
  ExternalLink,
  PanelTop,
  Pencil,
  Plus,
  Search,
  Trash2,
} from "@wso2/oxygen-ui-icons-react";

import { PORTAL_DELETE_CLICK, PORTAL_OPEN, type PortalAddEntryPoint } from "./featureUsage";
import { useManagedPortalList } from "./hooks";
import { NO_PERMISSION_TOOLTIP } from "./permissions";
import type { ManagedPortal } from "./types";
import {
  changeFailed,
  DELETE_FAILED_MESSAGE,
  deleteFailed,
  describeChange,
  failureMessage,
  isBeingChanged,
  operationOf,
} from "./utils/change";
import { PortalPublishAnimation } from "./PortalPublishAnimation";
import { usePortalFeature } from "./portContext";
import UnexpectedErrorState from "./components/UnexpectedErrorState";

/**
 * Create button, disabled with the no-permission tooltip when the user holds no
 * scope that creates portals, or with the host's message when the portal quota
 * is full. The span is required: a disabled MUI button sets `pointer-events:
 * none`, so a Tooltip on it never fires.
 */
function AddPortalButton({
  label,
  canCreate,
  onClick,
}: {
  label: string;
  /** Whether the user holds a scope that creates portals. */
  canCreate: boolean;
  onClick: () => void;
}) {
  const { host } = usePortalFeature();
  const limits = host.resourceLimits;
  const quotaFull = limits?.canCreate ? !limits.canCreate("portals") : false;
  const blocked = !canCreate || quotaFull;
  const button = (
    <Button
      variant="contained"
      onClick={onClick}
      startIcon={<Plus size={20} />}
      disabled={blocked}
    >
      {label}
    </Button>
  );
  if (!blocked) return button;
  return (
    <Tooltip title={!canCreate ? NO_PERMISSION_TOOLTIP : (limits?.limitMessage?.("portals") ?? "")}>
      <span style={{ display: "inline-flex" }}>{button}</span>
    </Tooltip>
  );
}

export type ManagedPortalsListProps = {
  /** Whether the user holds a scope that creates portals; Add/Create Portal is disabled otherwise. */
  canCreate: boolean;
  /** Whether the user holds a scope that updates portals; every Edit is disabled otherwise. */
  canUpdate: boolean;
  /** Whether the user holds a scope that deletes portals; every Delete is disabled otherwise. */
  canDelete: boolean;
  /** Switches parent to the create view; create is a full page, not a modal. `entryPoint` says from where, for usage analytics. */
  onCreate: (entryPoint: PortalAddEntryPoint) => void;
  /** Switches parent to the edit view for the given portal; edit is a full page, not a modal. */
  onEdit: (portal: ManagedPortal) => void;
};

/**
 * Short relative-time formatter local to this feature so the package stays
 * dependency-free. Picks the coarsest unit that fits a portal card ("3h ago",
 * "5d ago", "2mo ago"). Clock skew that puts the stamp in the future collapses
 * to "just now" rather than the misleading "3h ago".
 */
function shortRelative(iso: string | null | undefined): string {
  if (!iso) return "";
  const then = new Date(iso).getTime();
  if (Number.isNaN(then)) return "";
  const seconds = Math.round((Date.now() - then) / 1000);
  if (seconds < 60) return "just now";
  if (seconds < 3600) return `${Math.round(seconds / 60)}m ago`;
  if (seconds < 86400) return `${Math.round(seconds / 3600)}h ago`;
  if (seconds < 2592000) return `${Math.round(seconds / 86400)}d ago`;
  if (seconds < 31536000) return `${Math.round(seconds / 2592000)}mo ago`;
  return `${Math.round(seconds / 31536000)}y ago`;
}

export default function ManagedPortalsList({
  canCreate,
  canUpdate,
  canDelete,
  onCreate,
  onEdit,
}: ManagedPortalsListProps) {
  const { host } = usePortalFeature();
  // Whether the organization may write at all. Deliberately not
  // `canCreate("portals")`: that answers whether there is room for one MORE
  // portal, which says nothing about editing one that already exists — a full
  // quota must still leave its portals editable. `false` when the host
  // supplies no entitlements.
  const readOnly = host.resourceLimits?.readOnly ?? false;
  const { portals, isLoading, error, refetch, remove } = useManagedPortalList();
  const [deleteTarget, setDeleteTarget] = useState<ManagedPortal | null>(null);
  const [deleting, setDeleting] = useState(false);
  // A confirmation opened before the scope was lost closes rather than staying usable.
  useEffect(() => {
    if (!canDelete) setDeleteTarget(null);
  }, [canDelete]);

  const [searchQuery, setSearchQuery] = useState("");

  const filteredPortals = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    if (!q) return portals;
    return portals.filter(
      (portal) =>
        portal.name.toLowerCase().includes(q) ||
        portal.handle.toLowerCase().includes(q) ||
        (portal.description?.toLowerCase().includes(q) ?? false) ||
        (portal.url?.toLowerCase().includes(q) ?? false),
    );
  }, [portals, searchQuery]);

  const handleDeleteConfirm = async () => {
    if (!deleteTarget || deleting) return;
    // Rechecked here, not only on the card's button: the dialog can outlive the
    // scope that opened it.
    if (!canDelete) {
      setDeleteTarget(null);
      return;
    }
    host.trackFeature?.(PORTAL_DELETE_CLICK);
    setDeleting(true);
    try {
      await remove(deleteTarget.id);
      setDeleteTarget(null);
    } catch {
      // Hook already notified.
    } finally {
      setDeleting(false);
    }
  };

  // Nothing to show underneath yet, so the whole page gives way to the
  // illustrated state rather than a header over an empty grid. A refetch
  // failure with portals already on screen keeps the lighter inline Alert
  // below instead, so existing data never disappears because of a
  // transient reload error.
  if (error && portals.length === 0) {
    return (
      <PageContent fullWidth>
        <UnexpectedErrorState
          description="We couldn't load your API portals. This is usually temporary - try again in a moment."
          detail={error.message}
          onRetry={refetch}
        />
      </PageContent>
    );
  }

  return (
    <PageContent fullWidth>
      <Grid container spacing={2} sx={{ width: "100%", m: 0 }}>
        <Grid size={{ xs: 12 }}>
          <Box
            sx={{
              display: "flex",
              alignItems: "flex-start",
              justifyContent: "space-between",
              flexWrap: "nowrap",
              gap: 2,
            }}
          >
            <PageTitle sx={{ minWidth: 0, flex: 1 }}>
              <PageTitle.Header>Portals</PageTitle.Header>
              <PageTitle.SubHeader>
                Manage the portals for this organization.
              </PageTitle.SubHeader>
            </PageTitle>

            <Stack
              direction="row"
              spacing={1.5}
              sx={{ ml: "auto", flexShrink: 0 }}
            >
              {portals.length > 0 ? (
                <AddPortalButton label="Add Portal" canCreate={canCreate} onClick={() => onCreate("portals-list")} />
              ) : null}
            </Stack>
          </Box>
        </Grid>

        {error ? (
          <Grid size={{ xs: 12 }}>
            <Alert
              severity="error"
              action={<Button color="inherit" size="small" onClick={refetch}>Retry</Button>}
            >
              {error.message}
            </Alert>
          </Grid>
        ) : null}

        {isLoading ? (
          <Grid size={{ xs: 12 }}>
            <Typography variant="body2" color="text.secondary">
              Loading portals…
            </Typography>
          </Grid>
        ) : portals.length === 0 ? (
          <Grid size={{ xs: 12 }}>
            <Box
              sx={{
                display: "flex",
                alignItems: "center",
                justifyContent: "center",
                minHeight: "50vh",
                px: 3,
                py: 6,
              }}
            >
              <Stack
                spacing={1}
                alignItems="center"
                sx={{ maxWidth: 440, textAlign: "center" }}
              >
                <PortalPublishAnimation />
                <Typography variant="h5" sx={{ fontWeight: 700, pt: 2 }}>
                  Create your first portal
                </Typography>
                <Typography variant="body1" color="text.secondary" sx={{ opacity: 0.7 }}>
                  Set up a developer portal to help developers discover your APIs
                  and get started with your services.
                </Typography>
                <Box sx={{ pt: 2 }}>
                  <AddPortalButton label="Create Portal" canCreate={canCreate} onClick={() => onCreate("portals-empty-state")} />
                </Box>
              </Stack>
            </Box>
          </Grid>
        ) : (
          <>
            <Grid size={{ xs: 12 }}>
              <TextField
                fullWidth
                size="medium"
                placeholder="Search Portals..."
                value={searchQuery}
                onChange={(event) => setSearchQuery(event.target.value)}
                slotProps={{
                  htmlInput: { "aria-label": "Search portals" },
                  input: {
                    startAdornment: (
                      <InputAdornment position="start">
                        <Search size={20} />
                      </InputAdornment>
                    ),
                  },
                }}
              />
            </Grid>

            <Grid size={{ xs: 12 }}>
              {filteredPortals.length === 0 ? (
                <Typography variant="body2" color="text.secondary">
                  No portals found.
                </Typography>
              ) : (
                <Box
                  sx={{
                    display: "grid",
                    gridTemplateColumns: {
                      xs: "1fr",
                      md: "repeat(2, minmax(0, 1fr))",
                      xl: "repeat(3, minmax(0, 1fr))",
                    },
                    gap: 3,
                  }}
                >
                  {filteredPortals.map((portal) => {
                    const status = portal.status ?? "active";
                    const canVisit = status === "active" && Boolean(portal.url);
                    const isPending = status === "pending";
                    const isDeleting = status === "deleting";
                    // A pending portal with a change already exists; one without is being created.
                    const isChanging = isBeingChanged(portal);
                    // A failed change is repeated from the edit form, so the portal stays editable.
                    const isChangeFailed = changeFailed(portal);
                    // A failed deletion is finished by deleting again, not by editing.
                    const isDeleteFailed = deleteFailed(portal);
                    // Why a failed portal failed, for the user.
                    const failure = failureMessage(portal);
                    const canEdit = status === "active" || isChangeFailed;
                    return (
                      <Card
                        key={portal.id}
                        variant="outlined"
                        sx={{ display: "flex", minWidth: 0 }}
                      >
                        <CardContent
                          sx={{
                            p: 2.5,
                            "&:last-child": { pb: 2.5 },
                            display: "flex",
                            flexDirection: "column",
                            gap: 2,
                            flex: 1,
                            minWidth: 0,
                          }}
                        >
                          <Box
                            sx={{
                              display: "flex",
                              alignItems: "flex-start",
                              gap: 2,
                              flex: 1,
                            }}
                          >
                            {/* Tinted rounded square with a primary-coloured icon, like the API fallback tile. */}
                            <Avatar
                              sx={(theme) => ({
                                width: { xs: 64, sm: 72 },
                                height: { xs: 64, sm: 72 },
                                flexShrink: 0,
                                borderRadius: "25%",
                                color: "primary.main",
                                bgcolor: `color-mix(in srgb, ${theme.palette.primary.main} 14%, transparent)`,
                                border: 1,
                                borderColor: `color-mix(in srgb, ${theme.palette.primary.main} 35%, transparent)`,
                                opacity: isPending || isDeleting ? 0.4 : 1,
                              })}
                            >
                              <PanelTop size={32} />
                            </Avatar>
                            <Stack
                              spacing={0.5}
                              sx={{ flex: 1, minWidth: 0, pt: 0.5 }}
                            >
                              <Typography
                                variant="h6"
                                sx={{ fontWeight: 600, overflowWrap: "anywhere" }}
                              >
                                {portal.name}
                              </Typography>
                              <Typography
                                variant="body2"
                                color="text.secondary"
                                sx={{
                                  overflowWrap: "anywhere",
                                  display: "-webkit-box",
                                  WebkitBoxOrient: "vertical",
                                  WebkitLineClamp: 2,
                                  overflow: "hidden",
                                  lineHeight: 1.5,
                                  minHeight: "3em",
                                }}
                              >
                                {portal.description || ""}
                              </Typography>
                              {failure && (
                                <Typography variant="caption" color="error">
                                  {failure}
                                </Typography>
                              )}
                            </Stack>
                            <Tooltip
                              title={
                                !canUpdate
                                  ? NO_PERMISSION_TOOLTIP
                                  : isPending
                                    ? isChanging
                                      ? "Editing is available once the update completes."
                                      : "Editing is available once provisioning completes."
                                    : isDeleting
                                      ? "The portal is being deleted."
                                      : isDeleteFailed
                                        ? DELETE_FAILED_MESSAGE
                                      : isChangeFailed
                                        ? "Edit portal to repeat the change"
                                      : status === "failed"
                                        ? "Editing is disabled while the portal is in a failed state. Delete and re-create."
                                        : readOnly
                                          ? (host.resourceLimits?.readOnlyMessage ?? "")
                                          : "Edit portal"
                              }
                              arrow
                            >
                              <span>
                                <IconButton
                                  size="small"
                                  aria-label={`Edit ${portal.name}`}
                                  onClick={() => onEdit(portal)}
                                  disabled={!canEdit || readOnly || !canUpdate}
                                >
                                  <Pencil size={16} />
                                </IconButton>
                              </span>
                            </Tooltip>
                          </Box>

                          <Stack
                            spacing={2}
                            sx={{ borderTop: 1, borderColor: "divider", pt: 2 }}
                          >
                            <Box
                              sx={{
                                display: "flex",
                                alignItems: "center",
                                justifyContent: "space-between",
                                gap: 2,
                              }}
                            >
                              <Typography variant="body1" color="text.secondary">
                                Login environment
                              </Typography>
                              {portal.loginEnvironment ? (
                                <Chip
                                  label={portal.loginEnvironment}
                                  size="small"
                                  variant="outlined"
                                  sx={{ maxWidth: "55%" }}
                                />
                              ) : (
                                <Typography
                                  variant="body1"
                                  color="text.secondary"
                                >
                                  -
                                </Typography>
                              )}
                            </Box>
                            <Box
                              sx={{
                                display: "flex",
                                alignItems: "center",
                                justifyContent: "space-between",
                                gap: 2,
                              }}
                            >
                              <Typography variant="body1" color="text.secondary">
                                Updated
                              </Typography>
                              <Typography variant="body1">
                                {shortRelative(portal.updatedAt) || "-"}
                              </Typography>
                            </Box>
                          </Stack>

                          <Stack direction="row" spacing={1}>
                            {canVisit ? (
                              <Button
                                fullWidth
                                size="small"
                                sx={{ height: 36, minHeight: 36, py: 0.5 }}
                                variant="contained"
                                component="a"
                                href={portal.url}
                                onClick={() => host.trackFeature?.(PORTAL_OPEN)}
                                target="_blank"
                                rel="noopener noreferrer"
                                startIcon={<ExternalLink size={16} />}
                              >
                                Open Portal
                              </Button>
                            ) : (
                              <Button
                                fullWidth
                                size="small"
                                sx={{ height: 36, minHeight: 36, py: 0.5 }}
                                variant="contained"
                                disabled
                                startIcon={
                                  isPending || isDeleting ? (
                                    <CircularProgress size={16} color="inherit" />
                                  ) : undefined
                                }
                              >
                                {isPending
                                  ? isChanging
                                    ? describeChange(operationOf(portal))
                                    : "Creating portal..."
                                  : isDeleting
                                    ? "Deleting portal..."
                                    : isDeleteFailed
                                    ? "Deletion failed"
                                    : isChangeFailed
                                    ? "Update failed"
                                    : status === "failed"
                                    ? "Creation failed"
                                    : "Portal unavailable"}
                              </Button>
                            )}
                            {/* Keep deletion available so pending or failed portals can be recovered. */}
                            <Tooltip
                              title={
                                !canDelete
                                  ? NO_PERMISSION_TOOLTIP
                                  : isDeleting
                                    ? "The portal is being deleted."
                                    : "Delete portal"
                              }
                              arrow
                            >
                              {/* Wrapped: a disabled button fires no events, so the tooltip would never open. */}
                              <span style={{ display: "inline-flex", flexShrink: 0 }}>
                                <IconButton
                                  size="small"
                                  color="error"
                                  aria-label={`Delete ${portal.name}`}
                                  onClick={() => setDeleteTarget(portal)}
                                  disabled={isDeleting || !canDelete}
                                  sx={{
                                    width: 36,
                                    height: 36,
                                    flexShrink: 0,
                                  }}
                                >
                                  <Trash2 size={16} />
                                </IconButton>
                              </span>
                            </Tooltip>
                          </Stack>
                        </CardContent>
                      </Card>
                    );
                  })}
                </Box>
              )}
            </Grid>
          </>
        )}
      </Grid>

      <Dialog
        open={Boolean(deleteTarget)}
        onClose={deleting ? undefined : () => setDeleteTarget(null)}
      >
        <DialogTitle>Delete Portal</DialogTitle>
        <DialogContent>
          <DialogContentText>
            Are you sure you want to delete {deleteTarget?.name}?
          </DialogContentText>
        </DialogContent>
        <DialogActions>
          <Button
            onClick={() => setDeleteTarget(null)}
            variant="outlined"
            color="secondary"
            disabled={deleting}
          >
            Cancel
          </Button>
          <Button
            color="error"
            onClick={handleDeleteConfirm}
            disabled={deleting}
            startIcon={
              deleting ? (
                <CircularProgress size={16} color="inherit" />
              ) : undefined
            }
          >
            {deleting ? "Deleting…" : "Delete"}
          </Button>
        </DialogActions>
      </Dialog>
    </PageContent>
  );
}
