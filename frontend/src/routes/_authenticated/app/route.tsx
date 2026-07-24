import { createFileRoute } from "@tanstack/react-router";
import { PortalShell } from "@/components/rf/portal-shell";

export const Route = createFileRoute("/_authenticated/app")({
  component: PortalShell,
});
