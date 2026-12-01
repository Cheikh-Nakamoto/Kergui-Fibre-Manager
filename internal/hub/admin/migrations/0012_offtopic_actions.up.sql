-- The « Hors Kergui » gestures of the « Plaintes » page (issue #166): a
-- message made a complaint (« C'est une plainte »), a number ignored, a
-- message deleted, and a « numéro inconnu » complaint set aside (« Pas pour
-- Kergui »).
ALTER TYPE audit_action ADD VALUE IF NOT EXISTS 'WHATSAPP_OFFTOPIC_TO_COMPLAINT';
ALTER TYPE audit_action ADD VALUE IF NOT EXISTS 'WHATSAPP_NUMBER_IGNORED';
ALTER TYPE audit_action ADD VALUE IF NOT EXISTS 'WHATSAPP_OFFTOPIC_DELETED';
ALTER TYPE audit_action ADD VALUE IF NOT EXISTS 'COMPLAINT_NOT_FOR_KERGUI';
