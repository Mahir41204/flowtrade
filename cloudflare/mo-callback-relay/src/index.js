// mo-callback-relay: a stateless bounce for Motilal Oswal's hosted-login
// redirect (Model A -- see backend/internal/broker.HostedLoginBroker).
//
// MO's own vendor dashboard requires the registered callback URL to be a
// real, trusted HTTPS hostname -- it rejects http://localhost and doesn't
// accept a self-signed cert either. This Worker exists purely to satisfy
// that requirement without deploying the actual backend (which would also
// need a reachable database, and a Primary IP matching whatever host it ran
// on): it receives MO's redirect at mo-relay.wystone.tech, then immediately
// issues a second redirect back down to the RuleForge frontend running
// locally, carrying MO's query parameters through unchanged. The frontend's
// existing callback route (frontend/src/routes/_authenticated/app/
// brokers.callback.$broker.tsx) does the real work from there, using the
// session already sitting in its own localStorage.
//
// This never redirects anywhere other than the fixed LOCAL_CALLBACK_URL
// below -- only the query string is attacker/MO-controlled, not the
// destination host or path -- so it isn't an open redirector, and a forged
// query string can only produce a failed login attempt (MO's real API
// still has to accept whatever authtoken ends up in it).
export default {
  async fetch(request, env) {
    const incoming = new URL(request.url);
    const target = new URL(env.LOCAL_CALLBACK_URL);
    target.search = incoming.search;
    return Response.redirect(target.toString(), 302);
  },
};
