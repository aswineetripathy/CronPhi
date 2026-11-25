// Guest identity on this phone: the anonymous device token (C-01) and the session it's part of,
// kept in localStorage so closing the browser and reopening returns to the table (10.5).

const DEVICE = "cronphi.device";
const SESSION = "cronphi.session";
const ALLERGY_ASKED = "cronphi.allergyAsked.";

export interface StoredDevice {
  token: string;
  device_id: string;
  outlet_id: string;
}

export interface StoredSession {
  id: string;
  table_number: string;
}

function read<T>(k: string): T | null {
  try {
    const v = localStorage.getItem(k);
    return v ? (JSON.parse(v) as T) : null;
  } catch {
    return null;
  }
}

export const getDevice = () => read<StoredDevice>(DEVICE);
export const setDevice = (d: StoredDevice) => localStorage.setItem(DEVICE, JSON.stringify(d));
export const clearDevice = () => localStorage.removeItem(DEVICE);

export const getStoredSession = () => read<StoredSession>(SESSION);
export const setStoredSession = (s: StoredSession) => localStorage.setItem(SESSION, JSON.stringify(s));
export const clearStoredSession = () => localStorage.removeItem(SESSION);

/** C-20: the allergy question is asked once per device per session before the first order. */
export const allergyAsked = (sessionId: string) => localStorage.getItem(ALLERGY_ASKED + sessionId) === "1";
export const markAllergyAsked = (sessionId: string) => localStorage.setItem(ALLERGY_ASKED + sessionId, "1");
export const clearAllergyAsked = (sessionId: string) => localStorage.removeItem(ALLERGY_ASKED + sessionId);
