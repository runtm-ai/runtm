// Functional application scaffolding used by the deployment smoke test.
import { createAuthClient } from 'better-auth/react';

export const { signIn, signUp, signOut, useSession } = createAuthClient();
