import { createFileRoute, Outlet } from "@tanstack/react-router";

// Pure layout: this file's job is only to be the parent route for
// marketplace/index.tsx (the list) and marketplace/combine.tsx -- see
// TanStack Router's file-based routing convention, where a `foo.tsx` file
// alongside a `foo/` directory becomes the layout every route under
// `foo/` renders into via <Outlet />.
export const Route = createFileRoute("/_authenticated/app/marketplace")({
  component: () => <Outlet />,
});
