       IDENTIFICATION DIVISION.
       PROGRAM-ID. FPPROXYCLEAR.
       DATA DIVISION.
       WORKING-STORAGE SECTION.
       COPY "FLOWPILOT-TYPES.cpy".
       77  I                        PIC S9(9) COMP-5.
       PROCEDURE DIVISION.
           MOVE 0 TO WS-PROXY-COUNT
           MOVE 1 TO WS-PROXY-CURSOR
           PERFORM VARYING I FROM 1 BY 1 UNTIL I > 512
               MOVE 0 TO P-LEASED(I)
               MOVE 0 TO P-USED-CNT(I)
           END-PERFORM
           MOVE 0 TO RETURN-CODE
           GOBACK.
       END PROGRAM FPPROXYCLEAR.

       IDENTIFICATION DIVISION.
       PROGRAM-ID. FPPROXYADD.
       DATA DIVISION.
       WORKING-STORAGE SECTION.
       COPY "FLOWPILOT-TYPES.cpy".
       LINKAGE SECTION.
       01  L-ID                     PIC X(48).
       01  L-SERVER                 PIC X(128).
       01  L-PROTO                  PIC X(16).
       01  L-USER                   PIC X(64).
       01  L-PASS                   PIC X(64).
       01  L-GEO                    PIC X(16).
       01  L-STATUS                 PIC X(16).
       PROCEDURE DIVISION USING L-ID L-SERVER L-PROTO L-USER L-PASS L-GEO L-STATUS.
           IF WS-PROXY-COUNT >= 512
               MOVE -1 TO RETURN-CODE
               GOBACK
           END-IF
           ADD 1 TO WS-PROXY-COUNT
           MOVE L-ID     TO P-ID(WS-PROXY-COUNT)
           MOVE L-SERVER TO P-SERVER(WS-PROXY-COUNT)
           MOVE L-PROTO  TO P-PROTO(WS-PROXY-COUNT)
           MOVE L-USER   TO P-USER(WS-PROXY-COUNT)
           MOVE L-PASS   TO P-PASS(WS-PROXY-COUNT)
           MOVE L-GEO    TO P-GEO(WS-PROXY-COUNT)
           MOVE L-STATUS TO P-STATUS(WS-PROXY-COUNT)
           MOVE 0        TO P-LEASED(WS-PROXY-COUNT)
           MOVE 0        TO P-USED-CNT(WS-PROXY-COUNT)
           MOVE 0 TO RETURN-CODE
           GOBACK.
       END PROGRAM FPPROXYADD.

       IDENTIFICATION DIVISION.
       PROGRAM-ID. FPPROXYRESERVE.
       DATA DIVISION.
       WORKING-STORAGE SECTION.
       COPY "FLOWPILOT-TYPES.cpy".
       77  OFFSET                   PIC S9(9) COMP-5.
       77  CAND                     PIC S9(9) COMP-5.
       77  CHOSEN                   PIC S9(9) COMP-5.
       77  GEO-MATCH                PIC S9(9) COMP-5.
       LINKAGE SECTION.
       01  L-TASK-ID                PIC X(48).
       01  L-GEO                    PIC X(16).
       01  L-UNIQUE-MODE            PIC S9(9) COMP-5.
       01  L-OUT-IDX                PIC S9(9) COMP-5.
       01  L-OUT-SERVER             PIC X(128).
       01  L-OUT-PROTO              PIC X(16).
       01  L-OUT-USER               PIC X(64).
       01  L-OUT-PASS               PIC X(64).
       PROCEDURE DIVISION USING L-TASK-ID L-GEO L-UNIQUE-MODE
                                L-OUT-IDX L-OUT-SERVER
                                L-OUT-PROTO L-OUT-USER L-OUT-PASS.
           MOVE 0 TO L-OUT-IDX
           MOVE SPACES TO L-OUT-SERVER L-OUT-PROTO L-OUT-USER L-OUT-PASS
           IF WS-PROXY-COUNT <= 0
               MOVE -1 TO RETURN-CODE
               GOBACK
           END-IF
           IF WS-PROXY-CURSOR < 1 OR WS-PROXY-CURSOR > WS-PROXY-COUNT
               MOVE 1 TO WS-PROXY-CURSOR
           END-IF

           MOVE 0 TO CHOSEN
           PERFORM VARYING OFFSET FROM 0 BY 1
                   UNTIL OFFSET >= WS-PROXY-COUNT OR CHOSEN > 0
               COMPUTE CAND = FUNCTION MOD(WS-PROXY-CURSOR - 1 + OFFSET, WS-PROXY-COUNT) + 1
               IF FUNCTION TRIM(P-STATUS(CAND)) = "healthy"
                  AND (L-UNIQUE-MODE = 0 OR P-LEASED(CAND) = 0)
                   MOVE 0 TO GEO-MATCH
                   IF FUNCTION TRIM(L-GEO) = SPACES
                       MOVE 1 TO GEO-MATCH
                   ELSE
                       IF FUNCTION UPPER-CASE(FUNCTION TRIM(P-GEO(CAND)))
                          = FUNCTION UPPER-CASE(FUNCTION TRIM(L-GEO))
                           MOVE 1 TO GEO-MATCH
                       END-IF
                   END-IF
                   IF GEO-MATCH = 1
                       MOVE CAND TO CHOSEN
                   END-IF
               END-IF
           END-PERFORM

           IF CHOSEN = 0
               PERFORM VARYING OFFSET FROM 0 BY 1
                       UNTIL OFFSET >= WS-PROXY-COUNT OR CHOSEN > 0
                   COMPUTE CAND = FUNCTION MOD(WS-PROXY-CURSOR - 1 + OFFSET, WS-PROXY-COUNT) + 1
                   IF FUNCTION TRIM(P-STATUS(CAND)) = "healthy"
                      AND (L-UNIQUE-MODE = 0 OR P-LEASED(CAND) = 0)
                       MOVE CAND TO CHOSEN
                   END-IF
               END-PERFORM
           END-IF

           IF CHOSEN = 0
               MOVE -1 TO RETURN-CODE
               GOBACK
           END-IF

           IF L-UNIQUE-MODE NOT = 0
               MOVE 1 TO P-LEASED(CHOSEN)
           END-IF
           ADD 1 TO P-USED-CNT(CHOSEN)
           COMPUTE WS-PROXY-CURSOR = FUNCTION MOD(CHOSEN, WS-PROXY-COUNT) + 1

           MOVE CHOSEN           TO L-OUT-IDX
           MOVE P-SERVER(CHOSEN) TO L-OUT-SERVER
           MOVE P-PROTO(CHOSEN)  TO L-OUT-PROTO
           MOVE P-USER(CHOSEN)   TO L-OUT-USER
           MOVE P-PASS(CHOSEN)   TO L-OUT-PASS
           MOVE 0 TO RETURN-CODE
           GOBACK.
       END PROGRAM FPPROXYRESERVE.

       IDENTIFICATION DIVISION.
       PROGRAM-ID. FPPROXYRELEASE.
       DATA DIVISION.
       WORKING-STORAGE SECTION.
       COPY "FLOWPILOT-TYPES.cpy".
       LINKAGE SECTION.
       01  L-PROXY-IDX              PIC S9(9) COMP-5.
       PROCEDURE DIVISION USING L-PROXY-IDX.
           IF L-PROXY-IDX >= 1 AND L-PROXY-IDX <= WS-PROXY-COUNT
               MOVE 0 TO P-LEASED(L-PROXY-IDX)
           END-IF
           MOVE 0 TO RETURN-CODE
           GOBACK.
       END PROGRAM FPPROXYRELEASE.
