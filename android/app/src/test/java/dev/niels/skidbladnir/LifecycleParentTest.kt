package dev.niels.skidbladnir

import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class LifecycleParentTest {
    @Test fun parentEditSavesAndSendsOnlyTheHubIdentity() {
        val host = "mh-" + "1".repeat(32)
        val enrollment = "d-" + "2".repeat(32)
        val incarnation = "10000000-0000-4000-8000-000000000001"
        val identityJson = """{"protocol":"$LIFECYCLE_PROTOCOL","host":"$host","enrollment":"$enrollment","storeIncarnation":"$incarnation"}"""
        val advertisedJson = identityJson.dropLast(1) +
            ""","checkout":"checkout/1","launchProfiles":{"work":"scope"},"managedOrchestration":"managed-orchestration/1","currentProtocol":"$CURRENT_PROTOCOL"}"""
        val advertised = decodeLifecycleCapabilities(advertisedJson)
        assertEquals("checkout/1", advertised.checkout)
        assertEquals(mapOf("work" to "scope"), advertised.launchProfiles)
        assertEquals("managed-orchestration/1", advertised.managedOrchestration)
        assertEquals(CURRENT_PROTOCOL, advertised.currentProtocol)

        val authority = advertised.identity
        val target = LifecycleLiveTarget(
            LifecycleLiveAddress(authority.enrollment, authority.host, "10000000-0000-4000-8000-000000000002"),
            LifecycleBinding.Managed("10000000-0000-4000-8000-000000000003",
                LifecycleAccount.Subscriber(LifecycleAccount.SubscriberValue("3".repeat(64))),
                "10000000-0000-4000-8000-000000000004"),
        )
        val child = LifecycleParentEndpoint(target, incarnation, "10000000-0000-4000-8000-000000000005")
        val parent = child.copy(
            target = target.copy(address = target.address.copy(instance = "10000000-0000-4000-8000-000000000006")),
            sessionId = "10000000-0000-4000-8000-000000000007",
        )
        val request = LifecycleParentRequest(authority, "4".repeat(64), LifecycleParentBinding(child, parent, "revision"), null)
        val attempt = LifecycleParentAttempt(LifecycleOperationKey(incarnation, "10000000-0000-4000-8000-000000000008"), request)
        val saved = productJson.encodeToString(LifecycleParentAttempt.serializer(), attempt)
        val savedObject = productJson.parseToJsonElement(saved).jsonObject
        val savedRequest = savedObject.getValue("request").jsonObject
        val transmitted = productJson.parseToJsonElement(request.encode()).jsonObject
        val identity = productJson.parseToJsonElement(identityJson)
        assertEquals(identity, savedRequest["hub"])
        assertEquals(identity, transmitted["hub"])
        assertEquals("null", transmitted.getValue("next").toString())
        assertEquals(attempt, decodeSavedParentAttempt(saved))

        val advertisement = productJson.parseToJsonElement(advertisedJson).jsonObject
        for (field in listOf("checkout", "launchProfiles")) {
            val refusedHub = JsonObject(identity.jsonObject + (field to advertisement.getValue(field)))
            val refusedRequest = JsonObject(savedRequest + ("hub" to refusedHub))
            assertNull(decodeSavedParentAttempt(JsonObject(savedObject + ("request" to refusedRequest)).toString()))
        }
    }
}
