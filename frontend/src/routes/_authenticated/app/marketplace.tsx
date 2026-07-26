import { createFileRoute, Outlet } from "@tanstack/react-router";

// Pure layout: this file's job is only to be the parent route for
// marketplace/index.tsx (the list) and marketplace/$id.tsx (strategy
// detail) -- see db-design/TanStack Router's file-based routing
// convention, where a `foo.tsx` file alongside a `foo/` directory becomes
// the layout every route under `foo/` renders into via <Outlet />.
// Previously this file rendered the full strategy list directly with no
// <Outlet /> at all, which meant marketplace/$id could never actually
// render: the URL would change on "Details", but TanStack Router had
// nowhere to mount the child route, so the list page's own content just
// stayed on screen. That silently broke "Details" for all 10 strategies.
export const Route = createFileRoute("/_authenticated/app/marketplace")({
  component: () => <Outlet />,
});
