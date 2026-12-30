import { useQuery } from "@tanstack/react-query";
import { getGovernanceIdentity } from "@/lib/api/registry";

// The catalog intentionally omits management flags. Share the shell's session
// identity instead of fetching the private draft to decide which controls to show.
export function useRuntimeAdmin(enabled: boolean) {
  const identity = useQuery({
    queryKey: ["registry", "identity"],
    queryFn: ({ signal }) => getGovernanceIdentity(signal),
    enabled,
  });
  return enabled && identity.isSuccess && identity.data.is_admin;
}
